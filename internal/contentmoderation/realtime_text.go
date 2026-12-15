package contentmoderation

import (
	"context"
	"strings"

	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

// EvaluateRealtimeText scans plaintext transcript or text messages emitted on a
// Realtime WebRTC DataChannel or WebSocket session against the tenant/key/end-user
// word policies without transcoding RTP audio frames.
func (m *RuntimeModerator) EvaluateRealtimeText(ctx context.Context, tenantID, apiKeyID, endUserID, text string) (blocked bool, blockMessage string) {
	if !m.WordGuardEnabled() {
		return false, ""
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false, ""
	}
	if ctx == nil {
		ctx = context.Background()
	}
	normalizedTenant := coreauth.NormalizedTenantID(tenantID)
	wait := m.wordLoadTimeout
	if wait <= 0 {
		wait = wordPolicyWait
	}
	loadCtx, cancel := context.WithTimeout(ctx, wait)
	policies, err := m.words.LoadWordPolicies(loadCtx, normalizedTenant, strings.TrimSpace(apiKeyID), strings.TrimSpace(endUserID))
	cancel()
	if err != nil {
		m.warnPolicyStore(normalizedTenant, err)
	}
	contexts := m.wordContexts.policyContexts(policies)
	if len(contexts) == 0 {
		return false, ""
	}
	budget := newRegexBudget()
	if m.regexWork > 0 {
		budget.left.Store(m.regexWork)
	}
	verdict := scanWordUnits([]wordUnit{{text: trimmed}}, contexts, wordEvalOptions{budget: budget})
	verdict.RegexSkipped = budget.wasExceeded()
	m.logWordVerdict(normalizedTenant, verdict, len(trimmed))
	if verdict.Blocked {
		msg := strings.TrimSpace(verdict.BlockMessage)
		if msg == "" {
			msg = "content blocked by word policy"
		}
		return true, msg
	}
	return false, ""
}
