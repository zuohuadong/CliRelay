package auth

import (
	"net/http"
	"testing"
	"time"
)

func TestAntigravityTOSViolationDisablesCredential(t *testing.T) {
	auth := &Auth{
		ID:       "antigravity-user",
		Provider: "antigravity",
		Status:   StatusActive,
		Metadata: map[string]any{"email": "user@example.com"},
		ModelStates: map[string]*ModelState{
			"gemini-3-flash": {Status: StatusActive},
		},
	}
	failure := &Error{
		HTTPStatus: http.StatusForbidden,
		Message:    `{"error":{"code":403,"message":"This service has been disabled in this account for violation of Terms of Service.","status":"PERMISSION_DENIED","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"TOS_VIOLATION","metadata":{"appeal_url":"https://forms.gle/example"}}]}}`,
	}
	now := time.Now().UTC()
	effects := &resultStateEffects{}

	newCooldownService(nil).applyFailureLocked(auth, Result{Model: "gemini-3-flash", Error: failure}, now, effects)

	if !auth.Disabled || auth.Status != StatusDisabled {
		t.Fatalf("Disabled=%v Status=%q, want the suspended credential disabled", auth.Disabled, auth.Status)
	}
	if auth.StatusMessage == "" {
		t.Fatal("status message was not set")
	}
	if got := auth.Metadata["appeal_url"]; got != "https://forms.gle/example" {
		t.Fatalf("appeal_url = %#v", got)
	}
	state := auth.ModelStates["gemini-3-flash"]
	if state == nil || state.Status != StatusDisabled {
		t.Fatalf("model state = %+v, want disabled", state)
	}
	if !state.NextRetryAfter.IsZero() {
		t.Fatalf("model parked until %v, want no cooldown", state.NextRetryAfter)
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
