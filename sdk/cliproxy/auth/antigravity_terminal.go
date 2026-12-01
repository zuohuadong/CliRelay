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

// defaultAntigravityTOSPauseWindow is used when no configuration has been
// snapshotted yet, so a TOS 403 is still handled as the account-level refusal it
// is rather than as a per-model permission error.
const defaultAntigravityTOSPauseWindow = 30 * time.Minute

// pauseAntigravityForTOS benches a credential that Google suspended for a Terms
// of Service violation, and records why.
//
// It used to disable the credential for good, which took the whole account out
// of routing on the first 403 and needed an operator to put it back — including
// when the suspension was later lifted. A bench keeps the account out of the
// scheduler for the configured window (antigravity.tos-pause-window) while the
// appeal is pending, then lets a restored account return on its own. The
// credential is deliberately not marked Disabled: nothing about the token is
// broken, the upstream is refusing the account, and re-enabling it by hand is
// then unnecessary.
func pauseAntigravityForTOS(auth *Auth, failure *Error, now time.Time, window time.Duration) {
	if auth == nil {
		return
	}
	if window <= 0 {
		window = defaultAntigravityTOSPauseWindow
	}
	until := now.Add(window)
	message := "account suspended for Terms of Service violation; paused until " + until.Format(time.RFC3339)
	appealURL := antigravityTOSAppealURL(failure.Message)

	auth.Status = StatusError
	auth.Unavailable = true
	auth.NextRetryAfter = until
	auth.UpdatedAt = now
	auth.LastError = cloneError(failure)
	auth.StatusMessage = message
	if auth.Metadata == nil {
		auth.Metadata = make(map[string]any, 3)
	}
	auth.Metadata["tos_violation"] = true
	auth.Metadata["tos_pause_until"] = until.Format(time.RFC3339)
	if appealURL != "" {
		auth.Metadata["appeal_url"] = appealURL
		log.Warnf("antigravity auth %s suspended for TOS_VIOLATION, paused %s; appeal: %s", auth.ID, window, appealURL)
	} else {
		log.Warnf("antigravity auth %s suspended for TOS_VIOLATION, paused %s", auth.ID, window)
	}
	for _, state := range auth.ModelStates {
		if state == nil {
			continue
		}
		state.Status = StatusError
		state.Unavailable = true
		state.NextRetryAfter = until
		state.StatusMessage = message
		state.LastError = cloneError(failure)
		state.UpdatedAt = now
	}
}

// antigravityTOSPauseFor resolves the bench configured for this credential's
// tenant. The boolean reports whether the bench applies at all.
func (s cooldownService) antigravityTOSPauseFor(auth *Auth) (time.Duration, bool) {
	if auth == nil {
		return defaultAntigravityTOSPauseWindow, true
	}
	snapshot := s.manager.currentRuntimeConfigForTenant(auth.TenantID)
	if snapshot == nil || !snapshot.AntigravityTOSPauseEnabled {
		return 0, false
	}
	window := snapshot.AntigravityTOSPauseWindow
	if window <= 0 {
		window = defaultAntigravityTOSPauseWindow
	}
	return window, true
}
