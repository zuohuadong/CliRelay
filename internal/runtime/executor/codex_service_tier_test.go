package executor

import (
	"testing"

	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	"github.com/tidwall/gjson"
)

func TestApplyCodexServiceTierPolicy(t *testing.T) {
	baseBody := []byte(`{"model":"gpt-5.5","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]}]}`)

	t.Run("default follows the client fast switch", func(t *testing.T) {
		clientBody := []byte(`{"model":"gpt-5.5","service_tier":"fast","input":"hello"}`)
		out := applyCodexServiceTierPolicy(baseBody, clientBody, nil)
		if got := gjson.GetBytes(out, "service_tier").String(); got != "priority" {
			t.Fatalf("expected the client's fast to become priority, got %q", got)
		}
	})

	t.Run("default leaves a tier-less request alone", func(t *testing.T) {
		out := applyCodexServiceTierPolicy(baseBody, []byte(`{"model":"gpt-5.5","input":"hello"}`), nil)
		if gjson.GetBytes(out, "service_tier").Exists() {
			t.Fatalf("expected no service_tier, got %v", gjson.GetBytes(out, "service_tier").String())
		}
	})

	t.Run("default drops a tier the codex backend rejects", func(t *testing.T) {
		clientBody := []byte(`{"model":"gpt-5.5","service_tier":"flex","input":"hello"}`)
		out := applyCodexServiceTierPolicy(baseBody, clientBody, nil)
		if gjson.GetBytes(out, "service_tier").Exists() {
			t.Fatalf("expected flex to be dropped, got %v", gjson.GetBytes(out, "service_tier").String())
		}
	})

	t.Run("default keeps ultrafast when that is what the client asked for", func(t *testing.T) {
		clientBody := []byte(`{"model":"gpt-5.5","service_tier":"ultrafast","input":"hello"}`)
		out := applyCodexServiceTierPolicy(baseBody, clientBody, nil)
		if got := gjson.GetBytes(out, "service_tier").String(); got != "ultrafast" {
			t.Fatalf("expected ultrafast, got %q", got)
		}
	})

	t.Run("drop explicitly strips service_tier", func(t *testing.T) {
		auth := &cliproxyauth.Auth{
			Metadata: map[string]any{"codex_service_tier": "drop"},
		}
		clientBody := []byte(`{"model":"gpt-5.5","service_tier":"priority","input":"hello"}`)
		out := applyCodexServiceTierPolicy(baseBody, clientBody, auth)
		if gjson.GetBytes(out, "service_tier").Exists() {
			t.Fatalf("expected service_tier to be stripped, got %v", gjson.GetBytes(out, "service_tier").String())
		}
	})

	t.Run("priority forces priority tier", func(t *testing.T) {
		auth := &cliproxyauth.Auth{
			Metadata: map[string]any{"codex_service_tier": "priority"},
		}
		out := applyCodexServiceTierPolicy(baseBody, nil, auth)
		if got := gjson.GetBytes(out, "service_tier").String(); got != "priority" {
			t.Fatalf("expected service_tier=priority, got %q", got)
		}
	})

	t.Run("flex is dropped instead of sent", func(t *testing.T) {
		// The ChatGPT backend answers {"detail":"Unsupported service_tier: flex"},
		// so a "flex" policy means the field leaves without a tier at all.
		auth := &cliproxyauth.Auth{
			Attributes: map[string]string{"codex_service_tier": "flex"},
		}
		out := applyCodexServiceTierPolicy(baseBody, nil, auth)
		if gjson.GetBytes(out, "service_tier").Exists() {
			t.Fatalf("expected no service_tier, got %q", gjson.GetBytes(out, "service_tier").String())
		}
	})

	t.Run("pass passes client fast as priority", func(t *testing.T) {
		auth := &cliproxyauth.Auth{
			Metadata: map[string]any{"codex_service_tier": "pass"},
		}
		clientBody := []byte(`{"model":"gpt-5.5","service_tier":"fast","input":"hello"}`)
		out := applyCodexServiceTierPolicy(baseBody, clientBody, auth)
		if got := gjson.GetBytes(out, "service_tier").String(); got != "priority" {
			t.Fatalf("expected service_tier=priority when pass receives fast, got %q", got)
		}
	})

	t.Run("a flex policy drops whatever the client asked for", func(t *testing.T) {
		auth := &cliproxyauth.Auth{Metadata: map[string]any{"codex_service_tier": "flex"}}
		clientBody := []byte(`{"model":"gpt-5.5","service_tier":"scale","input":"hello"}`)
		out := applyCodexServiceTierPolicy(baseBody, clientBody, auth)
		if gjson.GetBytes(out, "service_tier").Exists() {
			t.Fatalf("expected no service_tier, got %q", gjson.GetBytes(out, "service_tier").String())
		}
	})

	t.Run("pass drops unknown/invalid client tier", func(t *testing.T) {
		auth := &cliproxyauth.Auth{
			Metadata: map[string]any{"codex_service_tier": "pass"},
		}
		clientBody := []byte(`{"model":"gpt-5.5","service_tier":"turbo","input":"hello"}`)
		out := applyCodexServiceTierPolicy(baseBody, clientBody, auth)
		if gjson.GetBytes(out, "service_tier").Exists() {
			t.Fatalf("expected unknown tier to be dropped, got %v", gjson.GetBytes(out, "service_tier").String())
		}
	})
}

func TestApplyCodexServiceTierPolicyGatewayDefault(t *testing.T) {
	body := []byte(`{"model":"gpt-6.1-terra","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}]}`)
	client := []byte(`{"model":"gpt-6.1-terra","service_tier":"flex","input":[]}`)

	t.Run("gateway pins priority over the client", func(t *testing.T) {
		out := applyCodexServiceTierPolicyWithGateway(body, client, nil, "priority")
		if got := gjson.GetBytes(out, "service_tier").String(); got != "priority" {
			t.Fatalf("service_tier = %q, want priority", got)
		}
	})

	t.Run("gateway leaves the client alone when unset", func(t *testing.T) {
		out := applyCodexServiceTierPolicyWithGateway(body, []byte(`{"service_tier":"fast"}`), nil, "")
		if got := gjson.GetBytes(out, "service_tier").String(); got != "priority" {
			t.Fatalf("service_tier = %q, want the client's fast as priority", got)
		}
	})

	t.Run("account policy beats the gateway", func(t *testing.T) {
		auth := &cliproxyauth.Auth{Metadata: map[string]any{"codex_service_tier": "drop"}}
		out := applyCodexServiceTierPolicyWithGateway(body, client, auth, "ultrafast")
		if gjson.GetBytes(out, "service_tier").Exists() {
			t.Fatalf("expected the account's drop to win, got %s", gjson.GetBytes(out, "service_tier").Raw)
		}
	})

	t.Run("account inherited means the gateway decides", func(t *testing.T) {
		auth := &cliproxyauth.Auth{Metadata: map[string]any{"codex_service_tier": "inherit"}}
		out := applyCodexServiceTierPolicyWithGateway(body, client, auth, "ultrafast")
		if got := gjson.GetBytes(out, "service_tier").String(); got != "ultrafast" {
			t.Fatalf("service_tier = %q, want ultrafast", got)
		}
	})
}
