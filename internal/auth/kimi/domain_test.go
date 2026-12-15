package kimi

import (
	"testing"

	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

func TestResolveKimiDomainAndEndpoints(t *testing.T) {
	if got := NormalizeKimiDomain(""); got != KimiDefaultDomain {
		t.Fatalf("NormalizeKimiDomain(\"\") = %q, want %q", got, KimiDefaultDomain)
	}
	if got := NormalizeKimiDomain("kimi-ai"); got != KimiAIDomain {
		t.Fatalf("NormalizeKimiDomain(\"kimi-ai\") = %q, want %q", got, KimiAIDomain)
	}
	if got := ResolveKimiOAuthHost("kimi.ai"); got != KimiAIOAuthHost {
		t.Fatalf("ResolveKimiOAuthHost(\"kimi.ai\") = %q, want %q", got, KimiAIOAuthHost)
	}
	if got := ResolveKimiAPIBaseURL("kimi.ai"); got != KimiAIAPIBaseURL {
		t.Fatalf("ResolveKimiAPIBaseURL(\"kimi.ai\") = %q, want %q", got, KimiAIAPIBaseURL)
	}

	authAI := &cliproxyauth.Auth{
		Provider: "kimi-ai",
		Metadata: map[string]any{"type": "kimi-ai"},
	}
	if got := ResolveKimiDomainFromAuth(authAI); got != KimiAIDomain {
		t.Fatalf("ResolveKimiDomainFromAuth(kimi-ai) = %q, want %q", got, KimiAIDomain)
	}
	if got := ResolveKimiBaseURL(authAI); got != KimiAIAPIBaseURL {
		t.Fatalf("ResolveKimiBaseURL(kimi-ai) = %q, want %q", got, KimiAIAPIBaseURL)
	}

	authDefault := &cliproxyauth.Auth{Provider: "kimi"}
	if got := ResolveKimiBaseURL(authDefault); got != KimiAPIBaseURL {
		t.Fatalf("ResolveKimiBaseURL(kimi) = %q, want %q", got, KimiAPIBaseURL)
	}
}
