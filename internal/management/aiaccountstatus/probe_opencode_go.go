package aiaccountstatus

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	managementapitools "github.com/router-for-me/CLIProxyAPI/v6/internal/management/apitools"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

// opencodeGoUsageURL is the account's own allowance report. It answers three
// windows (rolling 5 hours, weekly, monthly) with the percentage *used*, which
// is the shape the scheduler already reads for Z.ai coding plans.
const opencodeGoUsageURL = "https://opencode.ai/zen/go/v1/usage"

func probeOpenCodeGo(ctx context.Context, svc *managementapitools.Service, auth *coreauth.Auth) (ProbeResult, error) {
	body, err := doAuthGET(ctx, svc, auth, opencodeGoUsageURL, map[string]string{"Accept": "application/json"}, nil)
	if err != nil {
		return ProbeResult{}, err
	}
	return parseOpenCodeGoUsage(body)
}

type openCodeUsageWindow struct {
	Status   string   `json:"status"`
	Percent  *float64 `json:"percent"`
	ResetsAt string   `json:"resetsAt"`
}

func parseOpenCodeGoUsage(body []byte) (ProbeResult, error) {
	var response struct {
		Usage struct {
			Rolling openCodeUsageWindow `json:"rolling"`
			Weekly  openCodeUsageWindow `json:"weekly"`
			Monthly openCodeUsageWindow `json:"monthly"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return ProbeResult{}, fmt.Errorf("invalid OpenCode Go usage response")
	}
	windows := []struct {
		window  openCodeUsageWindow
		key     string
		label   string
		seconds int64
	}{
		{response.Usage.Rolling, "code_5h", "m_quota.code_5h", 18000},
		{response.Usage.Weekly, "code_week", "m_quota.code_weekly", 604800},
		{response.Usage.Monthly, "code_month", "m_quota.code_month", 30 * 24 * 60 * 60},
	}
	quotas := make([]usage.QuotaWindowDTO, 0, len(windows))
	for _, entry := range windows {
		if entry.window.Percent == nil {
			continue
		}
		remaining, err := zaiRemainingPercent(entry.window.Percent)
		if err != nil {
			return ProbeResult{}, err
		}
		quota := usage.QuotaWindowDTO{
			QuotaKey: entry.key, QuotaLabel: entry.label,
			WindowSeconds: entry.seconds, Percent: &remaining,
		}
		if entry.window.ResetsAt != "" {
			if at, err := time.Parse(time.RFC3339, entry.window.ResetsAt); err == nil {
				utc := at.UTC()
				quota.ResetAt = &utc
			}
		}
		quotas = append(quotas, quota)
	}
	if len(quotas) == 0 {
		return ProbeResult{}, fmt.Errorf("no supported OpenCode Go usage windows")
	}
	return ProbeResult{Quotas: quotas}, nil
}
