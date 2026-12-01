package devin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The session token prefix is mandatory on the wire: CloudCode's seat and chat
// endpoints reject a bare JWT, so a pasted token must be normalised before it is
// stored anywhere.
func TestFormatSessionTokenAddsTheMandatoryPrefix(t *testing.T) {
	cases := map[string]string{
		"eyJhbGciOiJIUzI1NiJ9.payload.sig": "devin-session-token$eyJhbGciOiJIUzI1NiJ9.payload.sig",
		"devin-session-token$abc":          "devin-session-token$abc",
		"  devin-session-token$abc  ":      "devin-session-token$abc",
		"opaque":                           "opaque",
	}
	for input, want := range cases {
		if got := FormatSessionToken(input); got != want {
			t.Errorf("FormatSessionToken(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestBuildAuthorizationURLUsesTheCliContinueEndpoint(t *testing.T) {
	svc := NewDevinAuthService(nil)
	svc.SetAppBaseURL("https://app.example")

	headless := svc.BuildAuthorizationURL("", "challenge", "state-1")
	for _, want := range []string{
		"https://app.example/auth/cli/continue?",
		"code_challenge=challenge",
		"code_challenge_method=S256",
		"state=state-1",
		"cli_pkce_marker=1",
	} {
		if !strings.Contains(headless, want) {
			t.Errorf("headless auth URL %q missing %q", headless, want)
		}
	}
	if strings.Contains(headless, "redirect_uri=") {
		t.Errorf("headless auth URL %q must not carry a redirect_uri", headless)
	}

	loopback := svc.BuildAuthorizationURL("http://127.0.0.1:1234/callback", "challenge", "state-2")
	if !strings.Contains(loopback, "redirect_uri=http%3A%2F%2F127.0.0.1%3A1234%2Fcallback") {
		t.Errorf("loopback auth URL %q missing the redirect_uri", loopback)
	}
	if strings.Contains(loopback, "cli_pkce_marker") {
		t.Errorf("loopback auth URL %q must not carry cli_pkce_marker", loopback)
	}
}

func TestExchangeCodeForTokenReadsTheTokenField(t *testing.T) {
	var gotBody map[string]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/cli/token" {
			t.Errorf("path = %q, want /auth/cli/token", r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"token":"eyJhbGciOiJIUzI1NiJ9.payload.sig"}`))
	}))
	defer server.Close()

	svc := NewDevinAuthService(nil)
	svc.SetAPIBaseURL(server.URL)

	token, err := svc.ExchangeCodeForToken(t.Context(), "the-code", "the-verifier")
	if err != nil {
		t.Fatalf("ExchangeCodeForToken: %v", err)
	}
	if token != "eyJhbGciOiJIUzI1NiJ9.payload.sig" {
		t.Fatalf("token = %q", token)
	}
	if gotBody["code"] != "the-code" || gotBody["code_verifier"] != "the-verifier" {
		t.Fatalf("posted body = %#v", gotBody)
	}
}

func TestExchangeCodeForTokenReportsUpstreamRejection(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"detail":"invalid code"}`))
	}))
	defer server.Close()

	svc := NewDevinAuthService(nil)
	svc.SetAPIBaseURL(server.URL)

	if _, err := svc.ExchangeCodeForToken(t.Context(), "bad", "verifier"); err == nil {
		t.Fatal("expected an error for a rejected code")
	}
}

func TestFetchSelfProfileReturnsTheAccountIdentity(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v3/self" {
			t.Errorf("path = %q, want /v3/self", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer devin-session-token$abc" {
			t.Errorf("Authorization = %q", got)
		}
		_, _ = w.Write([]byte(`{"user_name":"someone","user_id":"user-1","org_id":"org-1"}`))
	}))
	defer server.Close()

	svc := NewDevinAuthService(nil)
	svc.SetAPIBaseURL(server.URL)

	name, id, org, err := svc.FetchSelfProfile(t.Context(), "devin-session-token$abc")
	if err != nil {
		t.Fatalf("FetchSelfProfile: %v", err)
	}
	if name != "someone" || id != "user-1" || org != "org-1" {
		t.Fatalf("profile = %q/%q/%q", name, id, org)
	}
}

func TestGeneratePKCECodesProducesAS256Pair(t *testing.T) {
	codes, err := GeneratePKCECodes()
	if err != nil {
		t.Fatalf("GeneratePKCECodes: %v", err)
	}
	if codes.CodeVerifier == "" || codes.CodeChallenge == "" {
		t.Fatal("empty verifier or challenge")
	}
	if codes.CodeVerifier == codes.CodeChallenge {
		t.Fatal("challenge must be derived, not copied")
	}
}
