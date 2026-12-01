package devin

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

// fakeExchange answers the token exchange without touching the network.
type fakeExchange struct{}

func (fakeExchange) ExchangeCodeForToken(_ context.Context, code, verifier string) (string, error) {
	if code != "the-code" || verifier == "" {
		return "", errors.New("unexpected exchange input")
	}
	return "eyJhbGciOiJIUzI1NiJ9.payload.sig", nil
}

func (fakeExchange) CreateAuthRecord(_ context.Context, token string) (*coreauth.Auth, error) {
	if !strings.HasPrefix(token, "devin-session-token$") {
		return nil, errors.New("token was not normalised")
	}
	return &coreauth.Auth{ID: "devin-user", Provider: "devin", Label: "Devin (user)"}, nil
}

func TestStartOAuthLoginRegistersTheSessionAndReturnsTheURL(t *testing.T) {
	var registeredProvider, registeredState string
	var saved bool
	done := make(chan struct{})

	result, err := StartOAuthLogin(context.Background(), OAuthLoginOptions{
		Config:  &config.Config{},
		Auth:    fakeExchange{},
		AuthDir: t.TempDir(),
		CallbackTarget: func(path string) (string, error) {
			return "http://127.0.0.1:8317" + path, nil
		},
		WaitCallback: func(_, _, _ string, _ time.Duration) (map[string]string, error) {
			return map[string]string{"code": "the-code"}, nil
		},
		SaveRecord: func(context.Context, *coreauth.Auth) (string, error) {
			saved = true
			return "devin-user.json", nil
		},
		Sessions: SessionCallbacks{
			Register: func(state, provider string) { registeredState, registeredProvider = state, provider },
			Complete: func(string) { close(done) },
		},
	})
	if err != nil {
		t.Fatalf("StartOAuthLogin: %v", err)
	}
	if registeredProvider != "devin" {
		t.Fatalf("registered provider = %q", registeredProvider)
	}
	if result.State == "" || registeredState != result.State {
		t.Fatalf("state = %q / registered %q", result.State, registeredState)
	}
	if !strings.Contains(result.AuthURL, "app.devin.ai/auth/cli/continue") {
		t.Fatalf("auth url = %q", result.AuthURL)
	}
	// Without the panel (WebUI false) the flow is the CLI's headless form: Devin
	// renders the code instead of redirecting, so no redirect_uri is set.
	if strings.Contains(result.AuthURL, "redirect_uri=") {
		t.Fatalf("headless url must not carry a redirect_uri: %q", result.AuthURL)
	}
	if !strings.Contains(result.AuthURL, "cli_pkce_marker=1") {
		t.Fatalf("headless url must ask for the marker page: %q", result.AuthURL)
	}

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("login did not complete")
	}
	if !saved {
		t.Fatal("credential was not saved")
	}
}

func TestStartOAuthLoginReportsTheStateFailure(t *testing.T) {
	_, err := StartOAuthLogin(context.Background(), OAuthLoginOptions{
		Config:        &config.Config{},
		GenerateState: func() (string, error) { return "", errors.New("boom") },
	})
	if !errors.Is(err, ErrStateGeneration) {
		t.Fatalf("err = %v, want ErrStateGeneration", err)
	}
}

// The panel path has to answer Devin's one accepted redirect shape:
// http://127.0.0.1:<port>/callback, served by the loopback forwarder.
func TestStartOAuthLoginUsesTheLoopbackForwarderForThePanel(t *testing.T) {
	done := make(chan struct{})
	var startedProvider, startedTarget string
	var stopped bool
	result, err := StartOAuthLogin(context.Background(), OAuthLoginOptions{
		Config:  &config.Config{},
		Auth:    fakeExchange{},
		AuthDir: t.TempDir(),
		WebUI:   true,
		CallbackTarget: func(path string) (string, error) {
			return "http://127.0.0.1:8317" + path, nil
		},
		StartForwarder: func(_ int, provider, targetBase string) (CallbackForwarder, int, error) {
			startedProvider, startedTarget = provider, targetBase
			return "forwarder", 60123, nil
		},
		StopForwarder: func(context.Context, int, CallbackForwarder) { stopped = true },
		WaitCallback: func(_, _, _ string, _ time.Duration) (map[string]string, error) {
			return map[string]string{"code": "the-code"}, nil
		},
		SaveRecord: func(context.Context, *coreauth.Auth) (string, error) { return "devin-user.json", nil },
		Sessions:   SessionCallbacks{Complete: func(string) { close(done) }},
	})
	if err != nil {
		t.Fatalf("StartOAuthLogin: %v", err)
	}
	if startedProvider != "devin" {
		t.Fatalf("forwarder provider = %q", startedProvider)
	}
	if !strings.HasSuffix(startedTarget, CallbackPath) {
		t.Fatalf("forwarder target = %q, want it to end with %q", startedTarget, CallbackPath)
	}
	want := url.QueryEscape("http://127.0.0.1:60123/callback")
	if !strings.Contains(result.AuthURL, "redirect_uri="+want) {
		t.Fatalf("auth url must carry %q: %q", want, result.AuthURL)
	}
	if strings.Contains(result.AuthURL, "cli_pkce_marker") {
		t.Fatalf("panel url must redirect, not ask for a code: %q", result.AuthURL)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("login did not complete")
	}
	for i := 0; i < 50 && !stopped; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if !stopped {
		t.Fatal("forwarder was not stopped after the login finished")
	}
}

func TestStartOAuthLoginNeedsACallbackTarget(t *testing.T) {
	_, err := StartOAuthLogin(context.Background(), OAuthLoginOptions{Config: &config.Config{}})
	if !errors.Is(err, ErrAuthURL) {
		t.Fatalf("err = %v, want ErrAuthURL", err)
	}
}

func TestFinishLoginReportsACallbackError(t *testing.T) {
	failed := make(chan string, 1)
	finishDevinLogin(context.Background(), finishInput{
		state:   "s",
		authDir: t.TempDir(),
		timeout: time.Second,
		wait: func(_, _, _ string, _ time.Duration) (map[string]string, error) {
			return map[string]string{"error": "access_denied"}, nil
		},
		sessions: SessionCallbacks{SetError: func(_ string, message string) { failed <- message }},
	})
	select {
	case message := <-failed:
		if message != "access_denied" {
			t.Fatalf("message = %q", message)
		}
	case <-time.After(time.Second):
		t.Fatal("no failure was reported")
	}
}

// A callback that never arrives must fail the login rather than leave the panel
// polling a session that can no longer complete.
func TestFinishLoginReportsAWaitFailure(t *testing.T) {
	failed := make(chan string, 1)
	finishDevinLogin(context.Background(), finishInput{
		state:   "s",
		authDir: t.TempDir(),
		timeout: time.Second,
		wait: func(_, _, _ string, _ time.Duration) (map[string]string, error) {
			return nil, errors.New("timeout")
		},
		sessions: SessionCallbacks{SetError: func(_ string, message string) { failed <- message }},
	})
	select {
	case <-failed:
	case <-time.After(time.Second):
		t.Fatal("no failure was reported")
	}
}
