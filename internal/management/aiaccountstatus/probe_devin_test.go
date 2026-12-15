package aiaccountstatus

import (
	"context"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	"google.golang.org/protobuf/encoding/protowire"
)

func devinField(tag protowire.Number, value []byte) []byte {
	out := protowire.AppendTag(nil, tag, protowire.BytesType)
	return protowire.AppendBytes(out, value)
}

func devinVarint(tag protowire.Number, value uint64) []byte {
	out := protowire.AppendTag(nil, tag, protowire.VarintType)
	return protowire.AppendVarint(out, value)
}

// devinStatusFixture builds the GetUserStatus payload the Devin client parses:
// plan under 13/1/2, remaining percentages at 14 and 15, reset instants at
// 17 and 18.
func devinStatusFixture() []byte {
	planInfo := devinField(2, []byte("pro"))
	planStatus := append([]byte{}, devinField(1, planInfo)...)
	planStatus = append(planStatus, devinVarint(14, 62)...)
	planStatus = append(planStatus, devinVarint(15, 84)...)
	planStatus = append(planStatus, devinVarint(17, uint64(time.Now().Add(5*time.Hour).Unix()))...)
	planStatus = append(planStatus, devinVarint(18, uint64(time.Now().Add(72*time.Hour).Unix()))...)

	userStatus := append([]byte{}, devinField(3, []byte("zuohuadong"))...)
	userStatus = append(userStatus, devinField(7, []byte("zuohuadong@gmail.com"))...)
	userStatus = append(userStatus, devinField(13, planStatus)...)

	return devinField(1, userStatus)
}

func TestProbeDevinReadsSeatManagementQuota(t *testing.T) {
	var gotAuth, gotProtocol, gotContentType string
	var gotBody []byte

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotProtocol = r.Header.Get("Connect-Protocol-Version")
		gotContentType = r.Header.Get("Content-Type")
		body := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(body)
		gotBody = body
		w.Header().Set("Content-Type", "application/proto")
		_, _ = w.Write(devinStatusFixture())
	}))
	defer server.Close()

	auth := &coreauth.Auth{
		Provider:   "devin",
		Attributes: map[string]string{"session_token": "devin-session-token$abc", "base_url": server.URL},
	}

	result, err := probeDevin(context.Background(), nil, auth)
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	if gotAuth != "Basic devin-session-token$abc-devin-session-token$abc" {
		t.Fatalf("authorization = %q", gotAuth)
	}
	if gotProtocol != "1" || gotContentType != "application/proto" {
		t.Fatalf("connect headers = %q/%q", gotProtocol, gotContentType)
	}
	if len(gotBody) == 0 {
		t.Fatal("empty request body")
	}
	if result.PlanType != "pro" {
		t.Fatalf("plan = %q", result.PlanType)
	}
	if len(result.Quotas) != 2 {
		t.Fatalf("windows = %d: %+v", len(result.Quotas), result.Quotas)
	}
	byKey := map[string]float64{}
	for _, quota := range result.Quotas {
		byKey[quota.QuotaKey] = *quota.Percent
		if quota.ResetAt == nil {
			t.Fatalf("%s has no reset instant", quota.QuotaKey)
		}
	}
	if byKey["devin_daily"] != 62 || byKey["devin_weekly"] != 84 {
		t.Fatalf("remaining percent = %v, want 62/84", byKey)
	}
	if result.Quotas[0].QuotaLabel != "m_quota.devin_daily" || result.Quotas[1].QuotaLabel != "m_quota.devin_weekly" {
		t.Fatalf("labels = %q/%q", result.Quotas[0].QuotaLabel, result.Quotas[1].QuotaLabel)
	}
	if result.Quotas[0].WindowSeconds != devinDailyWindowSeconds || result.Quotas[1].WindowSeconds != devinWeeklyWindowSeconds {
		t.Fatalf("window widths = %d/%d", result.Quotas[0].WindowSeconds, result.Quotas[1].WindowSeconds)
	}
}

// A record carrying only a REST key (cog_…) has no session token; the card must
// say "no probe" instead of turning the account red.
func TestProbeDevinWithoutSessionTokenIsUnsupported(t *testing.T) {
	auth := &coreauth.Auth{Provider: "devin", Attributes: map[string]string{}}
	result, err := probeDevin(context.Background(), nil, auth)
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	if !result.Unsupported || result.UnsupportedReason != "missing_session_token" {
		t.Fatalf("result = %+v", result)
	}
}

func TestProbeDevinReportsUpstreamStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusUnauthorized)
	}))
	defer server.Close()

	auth := &coreauth.Auth{
		Provider:   "devin",
		Attributes: map[string]string{"session_token": "tok", "base_url": server.URL},
	}
	if _, err := probeDevin(context.Background(), nil, auth); err == nil {
		t.Fatal("expected an error for a 401")
	} else if got := err.Error(); got != "upstream http 401" {
		t.Fatalf("error = %q", got)
	}
}

// The fixture is protobuf, so a byte-order mistake would only show up as a
// parse failure. Guard the encoding helper itself.
func TestDevinStatusFixtureIsWellFormed(t *testing.T) {
	raw := devinStatusFixture()
	length, n := binary.Uvarint(raw[1:])
	if n <= 0 || int(length) > len(raw)-1-n {
		t.Fatalf("malformed fixture: length=%d n=%d len=%d", length, n, len(raw))
	}
}
