package auth

import (
	"context"
	"strings"
	"time"

	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/executor"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v6/sdk/config"
)

// SessionAffinityReleaseResult reports how many sticky bindings were released
// and how many remain active for the target scope.
type SessionAffinityReleaseResult struct {
	Removed        int `json:"removed"`
	CacheRemoved   int `json:"cache_removed"`
	LCPRemoved     int `json:"lcp_removed"`
	SharedReleased int `json:"shared_released"`
	Active         int `json:"active"`
}

func (s *SessionStickySelector) observeStickyWeightedPick(
	provider, model string,
	opts cliproxyexecutor.Options,
	available []*Auth,
	bound *Auth,
) {
	if s == nil || bound == nil || len(available) == 0 {
		return
	}
	dist := distributionFromMetadata(opts.Metadata)
	if dist != sdkconfig.DistributionWeighted {
		return
	}
	var target Selector
	if s.distribution != nil {
		target = s.distribution(dist)
	}
	if target == nil {
		target = s.fallback
	}
	if rr, ok := target.(*RoundRobinSelector); ok && rr != nil {
		rr.observeStickyPick(provider, model, opts, available, bound)
	}
}

func shouldPreserveStickyBinding(
	boundID, model string,
	limits stickyLimits,
	lookupAuth func(string) *Auth,
	now time.Time,
) bool {
	policy := limits.effectiveRebindOn(model)
	if policy == sdkconfig.StickyRebindOnAny {
		return false
	}
	if lookupAuth == nil || strings.TrimSpace(boundID) == "" {
		return false
	}
	boundAuth := lookupAuth(boundID)
	if boundAuth == nil || boundAuth.Disabled || boundAuth.Status == StatusDisabled {
		return false
	}
	if policy == sdkconfig.StickyRebindOnNever {
		return true
	}
	if policy == sdkconfig.StickyRebindOnQuota {
		return !isStickyQuotaOrAuthBlock(boundAuth, model, now)
	}
	return false
}

func isStickyQuotaOrAuthBlock(auth *Auth, model string, now time.Time) bool {
	if auth == nil {
		return true
	}
	if auth.Disabled || auth.Status == StatusDisabled {
		return true
	}
	if activeAuthQuotaCooldown(auth, now) {
		return true
	}
	if auth.LastError != nil && isPermanentOrQuotaHTTPStatus(auth.LastError.HTTPStatus) {
		if blocked, _, _ := isAuthBlockedForModel(auth, model, now); blocked {
			return true
		}
	}
	for _, key := range []string{strings.TrimSpace(model), canonicalModelKey(model)} {
		if key == "" || auth.ModelStates == nil {
			continue
		}
		state := auth.ModelStates[key]
		if state == nil {
			continue
		}
		if state.Status == StatusDisabled {
			return true
		}
		if activeModelQuotaCooldown(state, now) {
			return true
		}
		if state.Unavailable && (state.NextRetryAfter.IsZero() || now.Before(state.NextRetryAfter)) {
			if state.LastError != nil && isPermanentOrQuotaHTTPStatus(state.LastError.HTTPStatus) {
				return true
			}
		}
	}
	return false
}

func isPermanentOrQuotaHTTPStatus(code int) bool {
	switch code {
	case 401, 402, 403, 404:
		return true
	default:
		return false
	}
}

func extractTenantAndRawSession(stickyKey string) (tenantID, rawSession string) {
	parts := strings.SplitN(stickyKey, "|", 5)
	if len(parts) < 5 {
		return "", stickyKey
	}
	return parts[0], parts[4]
}

func matchesSessionIDQuery(rawSession, targetSessionID string) bool {
	rawSession = strings.TrimSpace(rawSession)
	targetSessionID = strings.TrimSpace(targetSessionID)
	if rawSession == "" || targetSessionID == "" {
		return false
	}
	if rawSession == targetSessionID {
		return true
	}
	// Session keys derived from body or execution prefix carry "<field>:<id>".
	if idx := strings.IndexByte(rawSession, ':'); idx > 0 && idx+1 < len(rawSession) {
		if strings.TrimSpace(rawSession[idx+1:]) == targetSessionID {
			return true
		}
	}
	return false
}

func (s *SessionStickySelector) recordWatermarkLocked(table *map[string]time.Time, key string, now time.Time) {
	if key == "" {
		return
	}
	if *table == nil {
		*table = make(map[string]time.Time)
	}
	limit := s.maxKeys
	if limit <= 0 {
		limit = sessionStickyMaxKeys
	}
	if len(*table) >= limit {
		for k, ts := range *table {
			if now.Sub(ts) > sessionStickyTTL {
				delete(*table, k)
			}
		}
		if len(*table) >= limit {
			*table = make(map[string]time.Time)
		}
	}
	(*table)[key] = now
}

func (s *SessionStickySelector) isBindingInvalidatedByWatermarkLocked(stickyKey, authID string, boundAt, now time.Time) bool {
	tenantID, rawSession := extractTenantAndRawSession(stickyKey)
	if len(s.releasedAuths) > 0 && authID != "" {
		if ts, ok := s.releasedAuths[authID]; ok {
			if now.Sub(ts) <= sessionStickyTTL && (boundAt.IsZero() || !boundAt.After(ts)) {
				return true
			}
		}
	}
	if len(s.releasedSessions) > 0 {
		for wmKey, ts := range s.releasedSessions {
			if now.Sub(ts) > sessionStickyTTL {
				continue
			}
			wmTenant, wmSession, hasSep := strings.Cut(wmKey, "|")
			if !hasSep {
				continue
			}
			if wmTenant != "" && tenantID != "" && wmTenant != tenantID {
				continue
			}
			if wmSession == "*" || matchesSessionIDQuery(rawSession, wmSession) {
				if boundAt.IsZero() || !boundAt.After(ts) {
					return true
				}
			}
		}
	}
	return false
}

func (s *SessionStickySelector) findBoundIDByRef(stickyKey, accountRef string, lookupAuth func(string) *Auth) string {
	if s == nil || accountRef == "" {
		return ""
	}
	s.mu.Lock()
	var mirroredID string
	if b := s.bindings[stickyKey]; b != nil && AffinityAccountRef(b.authID) == accountRef {
		mirroredID = b.authID
	}
	s.mu.Unlock()
	if mirroredID != "" {
		return mirroredID
	}
	return ""
}

func (s *SessionStickySelector) isSharedBindingInvalidated(
	stickyKey, accountRef string,
	available []*Auth,
	lookupAuth func(string) *Auth,
	now time.Time,
) bool {
	if s == nil {
		return false
	}
	authID := ""
	if matched := findAuthByRef(available, accountRef); matched != nil {
		authID = matched.ID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var boundAt time.Time
	if b := s.bindings[stickyKey]; b != nil {
		if authID == "" && AffinityAccountRef(b.authID) == accountRef {
			authID = b.authID
		}
		boundAt = b.boundAt
	}
	return s.isBindingInvalidatedByWatermarkLocked(stickyKey, authID, boundAt, now)
}

func (s *SessionStickySelector) invalidateMatching(
	ctx context.Context,
	tenantID string,
	match func(stickyKey string, binding *sessionStickyBinding) bool,
	recordWatermark func(now time.Time),
) SessionAffinityReleaseResult {
	if s == nil {
		return SessionAffinityReleaseResult{}
	}
	now := time.Now()
	type releasePair struct {
		key    string
		authID string
	}
	var toRelease []releasePair
	active := 0

	s.mu.Lock()
	if recordWatermark != nil {
		recordWatermark(now)
	}
	for key, binding := range s.bindings {
		if binding == nil || (!binding.expiresAt.IsZero() && now.After(binding.expiresAt)) {
			delete(s.bindings, key)
			continue
		}
		keyTenant, _ := extractTenantAndRawSession(key)
		if tenantID != "" && keyTenant != "" && keyTenant != tenantID {
			continue
		}
		if match(key, binding) {
			toRelease = append(toRelease, releasePair{key: key, authID: binding.authID})
			delete(s.bindings, key)
			continue
		}
		active++
	}
	s.mu.Unlock()

	sharedReleased := 0
	if store := s.deps.sessionAffinity(); store != nil && len(toRelease) > 0 {
		if ctx == nil {
			ctx = context.Background()
		}
		cleanCtx := context.WithoutCancel(ctx)
		for _, item := range toRelease {
			if item.authID == "" {
				continue
			}
			if err := store.Release(cleanCtx, item.key, AffinityAccountRef(item.authID)); err == nil {
				sharedReleased++
			}
		}
	}

	return SessionAffinityReleaseResult{
		Removed:        len(toRelease),
		CacheRemoved:   len(toRelease),
		LCPRemoved:     0,
		SharedReleased: sharedReleased,
		Active:         active,
	}
}

// InvalidateSessionAffinity releases all sticky bindings matching sessionID within tenantID.
func (m *Manager) InvalidateSessionAffinity(ctx context.Context, tenantID, sessionID string) SessionAffinityReleaseResult {
	sessionID = strings.TrimSpace(sessionID)
	if m == nil || sessionID == "" {
		return SessionAffinityReleaseResult{}
	}
	tenantID = normalizedTenantID(tenantID)
	m.mu.RLock()
	sticky := m.sessionStickySelector
	m.mu.RUnlock()
	if sticky == nil {
		return SessionAffinityReleaseResult{}
	}
	return sticky.invalidateMatching(ctx, tenantID, func(stickyKey string, _ *sessionStickyBinding) bool {
		_, rawSession := extractTenantAndRawSession(stickyKey)
		return matchesSessionIDQuery(rawSession, sessionID)
	}, func(now time.Time) {
		sticky.recordWatermarkLocked(&sticky.releasedSessions, tenantID+"|"+sessionID, now)
	})
}

// InvalidateAuthSessionAffinity releases all sticky bindings pinned to authID within tenantID.
func (m *Manager) InvalidateAuthSessionAffinity(ctx context.Context, tenantID, authID string) SessionAffinityReleaseResult {
	authID = strings.TrimSpace(authID)
	if m == nil || authID == "" {
		return SessionAffinityReleaseResult{}
	}
	tenantID = normalizedTenantID(tenantID)
	m.mu.RLock()
	sticky := m.sessionStickySelector
	m.mu.RUnlock()
	if sticky == nil {
		return SessionAffinityReleaseResult{}
	}
	return sticky.invalidateMatching(ctx, tenantID, func(_ string, binding *sessionStickyBinding) bool {
		return binding != nil && binding.authID == authID
	}, func(now time.Time) {
		sticky.recordWatermarkLocked(&sticky.releasedAuths, authID, now)
	})
}

// InvalidateAllSessionAffinity releases every active sticky binding within tenantID.
func (m *Manager) InvalidateAllSessionAffinity(ctx context.Context, tenantID string) SessionAffinityReleaseResult {
	if m == nil {
		return SessionAffinityReleaseResult{}
	}
	tenantID = normalizedTenantID(tenantID)
	m.mu.RLock()
	sticky := m.sessionStickySelector
	m.mu.RUnlock()
	if sticky == nil {
		return SessionAffinityReleaseResult{}
	}
	return sticky.invalidateMatching(ctx, tenantID, func(_ string, _ *sessionStickyBinding) bool {
		return true
	}, func(now time.Time) {
		sticky.recordWatermarkLocked(&sticky.releasedSessions, tenantID+"|*", now)
	})
}
