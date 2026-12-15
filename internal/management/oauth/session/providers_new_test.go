package session

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type mockRoundTripper func(*http.Request) (*http.Response, error)

func (f mockRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestNormalizeNewProviders(t *testing.T) {
	cases := map[string]string{
		"meta":            "meta",
		"meta-ai":         "meta",
		"muse":            "meta",
		"copilot":         "copilot",
		"github-copilot":  "copilot",
		"google-ultra":    "google-ultra",
		"google-ai-ultra": "google-ultra",
	}
	for input, want := range cases {
		if got, err := NormalizeProvider(input); err != nil || got != want {
			t.Fatalf("NormalizeProvider(%q) = (%q, %v), want (%q, nil)", input, got, err, want)
		}
	}
}

func TestTrustedCopilotAPIAllowlist(t *testing.T) {
	if !TrustedCopilotAPI("https://api.individual.githubcopilot.com") {
		t.Fatal("expected individual githubcopilot host to be trusted")
	}
	if !TrustedCopilotAPI("https://api.enterprise.githubcopilot.com") {
		t.Fatal("expected enterprise githubcopilot host to be trusted")
	}
	if TrustedCopilotAPI("https://evil.example.com") {
		t.Fatal("expected arbitrary third-party host to be rejected")
	}
}

func TestMintMetaAndRefreshGoogleUltra(t *testing.T) {
	client := &http.Client{
		Transport: mockRoundTripper(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/muse-code/key":
				if got := r.Header.Get("Authorization"); got != "Bearer meta-access-tok" {
					t.Fatalf("unexpected Authorization header: %q", got)
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"api_key":"muse-sk-123","key_id":"kid-1"}`)),
				}, nil
			case "/token":
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{"access_token":"ultra-acc-2","expires_in":3600,"token_type":"Bearer"}`)),
				}, nil
			default:
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader("not found")),
				}, nil
			}
		}),
	}

	keyResp, err := MintMetaAPIKey(context.Background(), client, "meta-access-tok", "https://api.meta.ai/muse-code/key")
	if err != nil {
		t.Fatalf("MintMetaAPIKey: %v", err)
	}
	if keyResp.APIKey != "muse-sk-123" {
		t.Fatalf("unexpected Meta key response: %+v", keyResp)
	}

	tokResp, err := RefreshGoogleUltraToken(context.Background(), client, "https://oauth2.googleapis.com/token", "cid", "csec", "refresh-1")
	if err != nil {
		t.Fatalf("RefreshGoogleUltraToken: %v", err)
	}
	if tokResp.AccessToken != "ultra-acc-2" {
		t.Fatalf("unexpected Google Ultra refresh response: %+v", tokResp)
	}
}
