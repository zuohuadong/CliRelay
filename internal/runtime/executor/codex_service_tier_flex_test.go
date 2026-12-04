package executor

import (
	"net/http"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/tidwall/gjson"
)

const codexFlexRefusal = `{"detail":"Unsupported service_tier: flex"}`

// TestCodexFlexPolicyDoesNotSendFlex pins the fix for a production outage of
// every Codex turn: the panel's "flex" policy used to forward service_tier
// "flex", a tier the ChatGPT backend does not have, and the whole request was
// refused with {"detail":"Unsupported service_tier: flex"}.
func TestCodexFlexPolicyDoesNotSendFlex(t *testing.T) {
	body := []byte(`{"model":"gpt-6.2-sol","input":[],"service_tier":"flex"}`)
	auth := codexOAuthAuth()
	auth.Metadata["codex_service_tier"] = "flex"
	out := applyCodexServiceTierPolicyWithGateway(body, body, auth, "")
	if tier := gjson.GetBytes(out, "service_tier"); tier.Exists() {
		t.Fatalf("service_tier=%q was sent to a backend that refuses it: %s", tier.String(), out)
	}
	// The rest of the body has to survive the edit.
	if got := gjson.GetBytes(out, "model").String(); got != "gpt-6.2-sol" {
		t.Fatalf("model = %q, want the request untouched apart from the tier", got)
	}
}

// TestCodexClientFlexIsDropped covers the client spelling: Codex Desktop sends
// service_tier "flex" in the body, and passing it through fails the turn.
func TestCodexClientFlexIsDropped(t *testing.T) {
	payload := []byte(`{"model":"gpt-6.2-sol","input":[],"service_tier":"flex"}`)
	out := applyCodexServiceTierPolicyWithGateway(payload, payload, codexOAuthAuth(), "")
	if tier := gjson.GetBytes(out, "service_tier"); tier.Exists() {
		t.Fatalf("service_tier=%q was passed through: %s", tier.String(), out)
	}
}

// TestCodexRetriesOnceWithoutServiceTier is the safety net: when an upstream
// still names the tier in its refusal, the request is sent again without it
// instead of failing the turn.
func TestCodexRetriesOnceWithoutServiceTier(t *testing.T) {
	env := newCodexExecEnv(t, &config.Config{})
	env.Upstream.respond = func(n int, _ codexWireCall) *http.Response {
		if n == 0 {
			return codexErrorResponse(http.StatusBadRequest, codexFlexRefusal)
		}
		return nil // the default completed stream
	}
	// The account pins a tier, so the outbound body carries one and the retry has
	// something to drop. (A client-sent "flex" never reaches the upstream: the
	// policy strips it first, which is the test above.)
	auth := codexOAuthAuth()
	auth.Metadata["codex_service_tier"] = "ultrafast"
	payload := `{"model":"gpt-5.4","stream":true,"input":[]}`
	out, err := env.Do(t, codexCall{Auth: auth, From: "openai-response", Payload: payload, Stream: true})
	if err != nil {
		t.Fatalf("the turn failed on a tier the gateway could drop: %v", err)
	}
	if !strings.Contains(string(out), "response.completed") {
		t.Fatalf("the retry did not reach the client: %q", out)
	}
	calls := env.Upstream.Calls()
	if len(calls) != 2 {
		t.Fatalf("upstream calls = %d, want the refused attempt and one retry", len(calls))
	}
	first, second := calls[0].Plain(t), calls[1].Plain(t)
	if tier := gjson.GetBytes(first, "service_tier"); !tier.Exists() {
		t.Fatalf("the test needs a first attempt that carried a tier: enc=%q", calls[0].Header.Get("Content-Encoding"))
	}
	if tier := gjson.GetBytes(second, "service_tier"); tier.Exists() {
		t.Fatalf("the retry still carried service_tier=%q", tier.String())
	}
}
