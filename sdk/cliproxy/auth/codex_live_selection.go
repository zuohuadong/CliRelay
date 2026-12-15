package auth

import (
	"context"
	"net/http"
	"strings"
	"sync"

	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
)

// SupportsCodexLiveOAuth reports whether a is an OAuth-backed Codex credential
// carrying an access_token suitable for Codex Live / OpenAI Realtime sessions.
func SupportsCodexLiveOAuth(a *Auth) bool {
	if a == nil || !strings.EqualFold(strings.TrimSpace(a.Provider), "codex") {
		return false
	}
	if strings.TrimSpace(a.Attributes["api_key"]) != "" {
		return false
	}
	token, _ := a.Metadata["access_token"].(string)
	return strings.TrimSpace(token) != ""
}

// SelectCodexOAuth selects an active Codex OAuth credential within the caller's
// tenant and routing-group scope, acquires its concurrency slot, and returns the
// cloned credential alongside an idempotent slot-release callback.
func (m *Manager) SelectCodexOAuth(ctx context.Context, opts cliproxyexecutor.Options) (*Auth, func(), error) {
	if m == nil {
		return nil, nil, &Error{Code: "provider_not_found", Message: "auth manager is nil"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	svc := newSelectorService(m)
	// Pass empty model to selectionScope so Codex OAuth credentials whose static
	// catalogue lists chat/responses models still qualify for Codex Live / Realtime.
	scope := newSelectionScope(m.currentRuntimeConfigForTenant(tenantIDFromMetadata(opts.Metadata)), "", opts.Metadata)
	scope.grants = m.sharedGrantIndex()

	m.mu.RLock()
	selected, _, err := svc.pickLocked(ctx, scope, "codex", opts, nil, SupportsCodexLiveOAuth, m.selectorForRoutingScopeLocked)
	if err != nil {
		m.mu.RUnlock()
		return nil, nil, err
	}
	authCopy := selected.Clone()
	m.mu.RUnlock()

	ensured := svc.ensureSelectedAuthIndex(authCopy, selected)
	releaseSlot, errSlot := m.acquireAccountSlot(selected)
	if errSlot != nil {
		return nil, nil, errSlot
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			if releaseSlot != nil {
				releaseSlot()
			}
		})
	}
	return ensured, release, nil
}

// ReportRealtimeAuthStatus feeds upstream Realtime HTTP/WebSocket handshake
// outcomes back into the standard Manager health and cooldown tracker.
func (m *Manager) ReportRealtimeAuthStatus(ctx context.Context, selected *Auth, model string, statusCode int, headers http.Header, errMsg string) {
	if m == nil || selected == nil || selected.ID == "" {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices {
		m.noteUpstreamSuccess(selected)
		m.MarkResult(ctx, Result{
			AuthID:   selected.ID,
			Provider: "codex",
			Model:    strings.TrimSpace(model),
			Success:  true,
			Headers:  headers,
		})
		return
	}
	if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden || statusCode == http.StatusTooManyRequests || statusCode >= http.StatusInternalServerError {
		if statusCode == http.StatusTooManyRequests || statusCode >= http.StatusInternalServerError {
			m.noteUpstreamPressure(selected)
		}
		code := "upstream_error"
		if statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden {
			code = "unauthorized"
		} else if statusCode == http.StatusTooManyRequests {
			code = "rate_limited"
		}
		m.MarkResult(ctx, Result{
			AuthID:   selected.ID,
			Provider: "codex",
			Model:    strings.TrimSpace(model),
			Success:  false,
			Headers:  headers,
			Error: &Error{
				Code:       code,
				Message:    strings.TrimSpace(errMsg),
				HTTPStatus: statusCode,
			},
		})
	}
}
