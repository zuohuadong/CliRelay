package auth

import (
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/tidwall/gjson"
)

// isTerminalAntigravityViolation reports whether a failure is Google's
// terminal TOS_VIOLATION answer for an Antigravity credential.
//
// The token keeps refreshing and the model catalog keeps loading, but every
// inference request is refused with 403 PERMISSION_DENIED. Cooling the model
// for a while and trying again cannot help: the account has to be appealed or
// replaced. Treating it as a generic 403 made the scheduler select the same
// suspended account after every cooldown, paying another upstream round trip
// per request to hear the same refusal.
func isTerminalAntigravityViolation(auth *Auth, failure *Error) bool {
	if !IsAntigravityAuth(auth) || failure == nil {
		return false
	}
	code := failure.HTTPStatus
	if code != 403 && code != 7 {
		return false
	}
	message := strings.ToLower(failure.Message)
	return strings.Contains(message, "tos_violation") ||
		strings.Contains(message, "violation of terms of service") ||
		strings.Contains(message, "service has been disabled in this account")
}

// antigravityTOSAppealURL extracts the appeal link the upstream includes with a
// TOS_VIOLATION detail, when present.
func antigravityTOSAppealURL(message string) string {
	body := strings.TrimSpace(message)
	if body == "" {
		return ""
	}
	for _, detail := range gjson.Get(body, "error.details").Array() {
		if !strings.EqualFold(strings.TrimSpace(detail.Get("reason").String()), "TOS_VIOLATION") {
			continue
		}
		return strings.TrimSpace(detail.Get("metadata.appeal_url").String())
	}
	return ""
}

// disableAntigravityForTOS removes a suspended credential from routing for good
// and records why, so the console can show the account as disabled instead of
// as a temporarily cooled model.
//
// MarkResult persists the auth after this returns, and every store mirrors
// Auth.Disabled into the credential's `disabled` key, so the decision survives
// a restart. Re-enabling the account is then an explicit operator action after
// the appeal succeeds.
func disableAntigravityForTOS(auth *Auth, failure *Error, now time.Time) {
	if auth == nil {
		return
	}
	auth.Disabled = true
	auth.Status = StatusDisabled
	auth.Unavailable = true
	auth.NextRetryAfter = time.Time{}
	auth.UpdatedAt = now
	auth.LastError = cloneError(failure)
	auth.StatusMessage = "account suspended for Terms of Service violation"
	if appealURL := antigravityTOSAppealURL(failure.Message); appealURL != "" {
		if auth.Metadata == nil {
			auth.Metadata = make(map[string]any, 2)
		}
		auth.Metadata["tos_violation"] = true
		auth.Metadata["appeal_url"] = appealURL
		log.Warnf("antigravity auth %s suspended for TOS_VIOLATION; appeal: %s", auth.ID, appealURL)
	} else {
		log.Warnf("antigravity auth %s suspended for TOS_VIOLATION", auth.ID)
	}
	for _, state := range auth.ModelStates {
		if state == nil {
			continue
		}
		state.Status = StatusDisabled
		state.Unavailable = true
		state.NextRetryAfter = time.Time{}
		state.StatusMessage = auth.StatusMessage
		state.LastError = cloneError(failure)
		state.UpdatedAt = now
	}
}
