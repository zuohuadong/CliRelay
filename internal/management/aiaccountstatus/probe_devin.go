package aiaccountstatus

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	devinauth "github.com/router-for-me/CLIProxyAPI/v6/internal/auth/devin"
	managementapitools "github.com/router-for-me/CLIProxyAPI/v6/internal/management/apitools"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/util"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	log "github.com/sirupsen/logrus"
)

const (
	// devinDailyWindowSeconds is the width of the rolling window the Devin
	// client draws as "today". The upstream reports only a percentage and a
	// reset instant, so the width has to come from here.
	devinDailyWindowSeconds  = int64(24 * 60 * 60)
	devinWeeklyWindowSeconds = int64(7 * 24 * 60 * 60)

	devinProbeTimeout = 30 * time.Second
)

// probeDevin reads the seat-management quota the Devin CLI itself shows.
//
// The endpoint is a Connect-RPC unary call (GetUserStatus), not JSON, and its
// Authorization header is "Basic <token>-<token>" rather than the bearer every
// other probe uses — so this one builds its request by hand instead of going
// through doAuthRequest, which always pins a server-resolved bearer token.
//
// Accounts without a session token are reported as unsupported instead of
// failing: the record also carries REST API keys (cog_…) that this channel
// cannot use, and a failed probe would paint those cards red.
func probeDevin(ctx context.Context, svc *managementapitools.Service, auth *coreauth.Auth) (ProbeResult, error) {
	session := authString(auth, "session_token", "api_key")
	if session == "" {
		return ProbeResult{Unsupported: true, UnsupportedReason: "missing_session_token"}, nil
	}

	base := strings.TrimRight(firstNonEmpty(
		authString(auth, "base_url", "server_url"),
		devinauth.DefaultServerURL,
	), "/")
	endpoint := base + devinauth.DevinGetUserStatusPath

	body := devinauth.BuildGetUserStatusRequest(session, devinauth.GenerateDeviceFingerprint(session))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(body)))
	if err != nil {
		return ProbeResult{}, err
	}
	req.Header.Set("Authorization", fmt.Sprintf("Basic %s-%s", session, session))
	req.Header.Set("Connect-Protocol-Version", "1")
	req.Header.Set("Content-Type", "application/proto")
	req.Header.Set("Accept", "*/*")
	// The Devin client sends an empty User-Agent on seat management calls.
	req.Header["User-Agent"] = []string{""}

	client := util.NewHTTPClient(devinProbeTimeout)
	if svc != nil {
		if target, parseErr := url.Parse(endpoint); parseErr == nil {
			if transport := svc.APICallTransportForURL(auth, target); transport != nil {
				client.Transport = transport
			}
		}
	}

	resp, err := client.Do(req)
	if err != nil {
		return ProbeResult{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return ProbeResult{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// The error body is protobuf on this endpoint, so it is not worth echoing;
		// the status alone is what an operator needs to see.
		log.WithFields(log.Fields{"provider": "devin", "status": resp.StatusCode}).
			Warn("devin quota probe rejected")
		return ProbeResult{}, fmt.Errorf("upstream http %d", resp.StatusCode)
	}

	status, err := devinauth.ParseGetUserStatusResponse(raw)
	if err != nil {
		return ProbeResult{}, fmt.Errorf("parse devin user status: %w", err)
	}
	return devinProbeResult(status), nil
}

// devinProbeResult maps GetUserStatus onto the shared quota DTO.
//
// Both windows carry the *remaining* percentage, which is what every other
// card draws: the upstream already reports it that way, so there is no
// 100-minus inversion here.
func devinProbeResult(status *devinauth.DevinUserStatus) ProbeResult {
	result := ProbeResult{}
	if status == nil {
		return result
	}
	result.PlanType = strings.ToLower(strings.TrimSpace(status.Plan))

	quotas := make([]usage.QuotaWindowDTO, 0, 2)
	if status.DailyQuotaRemainingPercent > 0 || !status.DailyQuotaResetAt.IsZero() {
		daily := status.DailyQuotaRemainingPercent
		if daily < 0 {
			daily = 0
		}
		if daily > 100 {
			daily = 100
		}
		window := usage.QuotaWindowDTO{
			QuotaKey:      "devin_daily",
			QuotaLabel:    "m_quota.devin_daily",
			Percent:       floatPtr(float64(daily)),
			Value:         formatPercent(float64(daily)),
			WindowSeconds: devinDailyWindowSeconds,
		}
		if !status.DailyQuotaResetAt.IsZero() {
			reset := status.DailyQuotaResetAt.UTC()
			window.ResetAt = &reset
		}
		quotas = append(quotas, window)
	}
	if status.WeeklyQuotaRemainingPercent > 0 || !status.WeeklyQuotaResetAt.IsZero() {
		weekly := status.WeeklyQuotaRemainingPercent
		if weekly < 0 {
			weekly = 0
		}
		if weekly > 100 {
			weekly = 100
		}
		window := usage.QuotaWindowDTO{
			QuotaKey:      "devin_weekly",
			QuotaLabel:    "m_quota.devin_weekly",
			Percent:       floatPtr(float64(weekly)),
			Value:         formatPercent(float64(weekly)),
			WindowSeconds: devinWeeklyWindowSeconds,
		}
		if !status.WeeklyQuotaResetAt.IsZero() {
			reset := status.WeeklyQuotaResetAt.UTC()
			window.ResetAt = &reset
		}
		quotas = append(quotas, window)
	}
	result.Quotas = quotas
	return result
}

func floatPtr(value float64) *float64 {
	return &value
}
