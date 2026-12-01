package auth

import (
	"net/http"
	"testing"
	"time"

	sdkconfig "github.com/router-for-me/CLIProxyAPI/v6/sdk/config"
)

func antigravityTOSFailure() *Error {
	return &Error{
		HTTPStatus: http.StatusForbidden,
		Message:    `{"error":{"code":403,"message":"This service has been disabled in this account for violation of Terms of Service.","status":"PERMISSION_DENIED","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"TOS_VIOLATION","metadata":{"appeal_url":"https://forms.gle/example"}}]}}`,
	}
}

func TestAntigravityTOSViolationBenchesCredential(t *testing.T) {
	auth := &Auth{
		ID:       "antigravity-user",
		Provider: "antigravity",
		Status:   StatusActive,
		Metadata: map[string]any{"email": "user@example.com"},
		ModelStates: map[string]*ModelState{
			"gemini-3-flash": {Status: StatusActive},
		},
	}
	now := time.Now().UTC()
	effects := &resultStateEffects{}

	newCooldownService(nil).applyFailureLocked(auth, Result{Model: "gemini-3-flash", Error: antigravityTOSFailure()}, now, effects)

	// A TOS suspension is not a broken token: the credential must stay enabled so
	// a restored account returns without an operator touching the file.
	if auth.Disabled {
		t.Fatal("a TOS suspension must bench the credential, not disable it")
	}
	if !auth.Unavailable {
		t.Fatal("the suspended credential is still selectable")
	}
	if got, want := auth.NextRetryAfter.Round(time.Second), now.Add(defaultAntigravityTOSPauseWindow).Round(time.Second); !got.Equal(want) {
		t.Fatalf("NextRetryAfter = %s, want %s (the configured bench)", got, want)
	}
	if auth.StatusMessage == "" {
		t.Fatal("status message was not set")
	}
	if got := auth.Metadata["appeal_url"]; got != "https://forms.gle/example" {
		t.Fatalf("appeal_url = %#v", got)
	}
	if got := auth.Metadata["tos_violation"]; got != true {
		t.Fatalf("tos_violation = %#v, want true", got)
	}
	if _, ok := auth.Metadata["tos_pause_until"]; !ok {
		t.Fatal("tos_pause_until was not recorded")
	}
	state := auth.ModelStates["gemini-3-flash"]
	if state == nil || !state.Unavailable {
		t.Fatalf("model state = %+v, want unavailable", state)
	}
	if !state.NextRetryAfter.Equal(auth.NextRetryAfter) {
		t.Fatalf("model parked until %v, want %v", state.NextRetryAfter, auth.NextRetryAfter)
	}
}

func TestAntigravityTOSBenchUsesTheConfiguredWindow(t *testing.T) {
	auth := &Auth{
		ID:       "antigravity-user",
		Provider: "antigravity",
		Status:   StatusActive,
	}
	now := time.Now().UTC()

	pauseAntigravityForTOS(auth, antigravityTOSFailure(), now, 5*time.Minute)

	if got, want := auth.NextRetryAfter, now.Add(5*time.Minute); !got.Equal(want) {
		t.Fatalf("NextRetryAfter = %s, want %s", got, want)
	}
}

func TestAntigravityTOSBenchFallsBackToTheDefaultWindow(t *testing.T) {
	auth := &Auth{ID: "antigravity-user", Provider: "antigravity", Status: StatusActive}
	now := time.Now().UTC()

	pauseAntigravityForTOS(auth, antigravityTOSFailure(), now, 0)

	if got, want := auth.NextRetryAfter, now.Add(defaultAntigravityTOSPauseWindow); !got.Equal(want) {
		t.Fatalf("NextRetryAfter = %s, want the default bench %s", got, want)
	}
}

func TestOrdinaryAntigravityForbiddenStaysCooled(t *testing.T) {
	auth := &Auth{
		ID:       "antigravity-user",
		Provider: "antigravity",
		Status:   StatusActive,
		ModelStates: map[string]*ModelState{
			"gemini-3-flash": {Status: StatusActive},
		},
	}
	failure := &Error{
		HTTPStatus: http.StatusForbidden,
		Message:    `{"error":{"code":403,"message":"region not allowed","status":"PERMISSION_DENIED"}}`,
	}
	now := time.Now().UTC()
	effects := &resultStateEffects{}

	newCooldownService(nil).applyFailureLocked(auth, Result{Model: "gemini-3-flash", Error: failure}, now, effects)

	if auth.Disabled {
		t.Fatal("an ordinary 403 must not disable the credential")
	}
	state := auth.ModelStates["gemini-3-flash"]
	if state == nil || state.NextRetryAfter.IsZero() {
		t.Fatal("an ordinary 403 must still cool the model down")
	}
}

// With the bench switched off, a TOS refusal is handled as the ordinary 403 it
// otherwise is: the model cools down and the credential stays selectable, which
// is what an operator who configured "off" asked for.
func TestAntigravityTOSBenchCanBeSwitchedOff(t *testing.T) {
	cfg := &sdkconfig.Config{}
	cfg.Antigravity.TOSPauseWindow = "off"
	manager := &Manager{}
	manager.SetConfig(cfg)

	auth := &Auth{
		ID:       "antigravity-user",
		Provider: "antigravity",
		Status:   StatusActive,
		ModelStates: map[string]*ModelState{
			"gemini-3-flash": {Status: StatusActive},
		},
	}
	now := time.Now().UTC()
	effects := &resultStateEffects{}

	newCooldownService(manager).applyFailureLocked(auth, Result{Model: "gemini-3-flash", Error: antigravityTOSFailure()}, now, effects)

	if auth.Metadata["tos_violation"] != nil {
		t.Fatal("the disabled bench must not record a TOS pause")
	}
	state := auth.ModelStates["gemini-3-flash"]
	if state == nil || state.NextRetryAfter.IsZero() {
		t.Fatal("the disabled bench must fall through to the ordinary 403 cooldown")
	}
	if _, ok := auth.Metadata["tos_pause_until"]; ok {
		t.Fatal("the disabled bench must not park the credential")
	}
}

// A configured window is read from the tenant snapshot, so the bench follows a
// config reload instead of a restart.
func TestAntigravityTOSBenchFollowsConfiguredWindow(t *testing.T) {
	cfg := &sdkconfig.Config{}
	cfg.Antigravity.TOSPauseWindow = "10m"
	manager := &Manager{}
	manager.SetConfig(cfg)

	auth := &Auth{ID: "antigravity-user", Provider: "antigravity", Status: StatusActive}
	now := time.Now().UTC()
	effects := &resultStateEffects{}

	newCooldownService(manager).applyFailureLocked(auth, Result{Model: "gemini-3-flash", Error: antigravityTOSFailure()}, now, effects)

	window, ok := newCooldownService(manager).antigravityTOSPauseFor(auth)
	if !ok || window != 10*time.Minute {
		t.Fatalf("window = %s (enabled=%v), want 10m", window, ok)
	}
	if got, want := auth.NextRetryAfter, now.Add(10*time.Minute); !got.Equal(want) {
		t.Fatalf("NextRetryAfter = %s, want %s", got, want)
	}
}
