package management

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

func (h *Handler) lookupTenantAuthForAffinity(tenantID, name, authIndex string) (*coreauth.Auth, bool) {
	name = strings.TrimSpace(name)
	authIndex = strings.TrimSpace(authIndex)
	if h == nil || h.authManager == nil || (name == "" && authIndex == "") {
		return nil, false
	}
	candidates := h.authManager.ListUsableForTenant(tenantID)
	if authIndex == "" {
		for _, auth := range candidates {
			if auth == nil {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(auth.ID), name) ||
				strings.EqualFold(strings.TrimSpace(auth.FileName), name) ||
				strings.EqualFold(strings.TrimSpace(stripTenantPrefix(auth.ID, tenantID)), name) {
				return auth, true
			}
		}
		return nil, false
	}
	for _, auth := range candidates {
		if auth == nil {
			continue
		}
		if name != "" &&
			!strings.EqualFold(strings.TrimSpace(auth.ID), name) &&
			!strings.EqualFold(strings.TrimSpace(auth.FileName), name) &&
			!strings.EqualFold(strings.TrimSpace(stripTenantPrefix(auth.ID, tenantID)), name) {
			continue
		}
		if strings.TrimSpace(auth.EnsureIndex()) == authIndex {
			return auth, true
		}
	}
	return nil, false
}

func stripTenantPrefix(id, tenantID string) string {
	prefix := strings.TrimSpace(tenantID) + "/"
	if prefix != "/" && strings.HasPrefix(id, prefix) {
		return strings.TrimPrefix(id, prefix)
	}
	return id
}

// DeleteSessionAffinity handles DELETE /v0/management/routing/session-affinity
// (and /v8/management/routing/session-affinity) to release sticky session
// bindings online without restarting the gateway.
//
// Supported query selectors (mutually exclusive):
//   - session_id=<id>: release bindings for a single client conversation
//   - auth_index=<idx> and/or name=<credential>: release all bindings pinned to one credential
//   - all=true: release every active sticky binding in the current tenant
func (h *Handler) DeleteSessionAffinity(c *gin.Context) {
	if h == nil || h.authManager == nil {
		writeError(c, http.StatusServiceUnavailable, "auth_manager_unavailable", "core auth manager unavailable")
		return
	}
	tenantID := effectiveTenantID(c)

	rawSessionID, hasSessionParam := c.GetQuery("session_id")
	rawAuthIndex, hasAuthIndexParam := c.GetQuery("auth_index")
	rawName, hasNameParam := c.GetQuery("name")
	rawAll, hasAllParam := c.GetQuery("all")
	releaseAll := false
	if hasAllParam {
		if parsed, err := strconv.ParseBool(strings.TrimSpace(rawAll)); err == nil && parsed {
			releaseAll = true
		}
	}
	hasCredentialParam := hasAuthIndexParam || hasNameParam

	modes := 0
	if hasSessionParam {
		modes++
	}
	if hasCredentialParam {
		modes++
	}
	if releaseAll {
		modes++
	}
	if modes > 1 {
		writeError(c, http.StatusBadRequest, "invalid_selector", "specify only one of session_id, credential (auth_index/name), or all=true")
		return
	}
	if modes == 0 {
		writeError(c, http.StatusBadRequest, "missing_selector", "session_id, auth_index, name, or all=true is required")
		return
	}

	if releaseAll {
		result := h.authManager.InvalidateAllSessionAffinity(c.Request.Context(), tenantID)
		c.JSON(http.StatusOK, gin.H{
			"status":          "ok",
			"all":             true,
			"removed":         result.Removed,
			"cache_removed":   result.CacheRemoved,
			"lcp_removed":     result.LCPRemoved,
			"shared_released": result.SharedReleased,
			"active":          result.Active,
		})
		return
	}

	if hasSessionParam {
		sessionID := strings.TrimSpace(rawSessionID)
		if sessionID == "" {
			writeError(c, http.StatusBadRequest, "invalid_session_id", "invalid session_id")
			return
		}
		result := h.authManager.InvalidateSessionAffinity(c.Request.Context(), tenantID, sessionID)
		c.JSON(http.StatusOK, gin.H{
			"status":          "ok",
			"session_id":      sessionID,
			"removed":         result.Removed,
			"cache_removed":   result.CacheRemoved,
			"lcp_removed":     result.LCPRemoved,
			"shared_released": result.SharedReleased,
			"active":          result.Active,
		})
		return
	}

	authIndex := strings.TrimSpace(rawAuthIndex)
	name := strings.TrimSpace(rawName)
	if authIndex == "" && name == "" {
		writeError(c, http.StatusBadRequest, "invalid_credential_selector", "auth_index or name must not be empty")
		return
	}
	targetAuth, okTarget := h.lookupTenantAuthForAffinity(tenantID, name, authIndex)
	if !okTarget || targetAuth == nil {
		writeError(c, http.StatusNotFound, "auth_not_found", "auth not found")
		return
	}
	resolvedIndex := strings.TrimSpace(targetAuth.EnsureIndex())
	result := h.authManager.InvalidateAuthSessionAffinity(c.Request.Context(), tenantID, targetAuth.ID)
	c.JSON(http.StatusOK, gin.H{
		"status":          "ok",
		"auth_index":      resolvedIndex,
		"name":            strings.TrimSpace(targetAuth.FileName),
		"removed":         result.Removed,
		"cache_removed":   result.CacheRemoved,
		"lcp_removed":     result.LCPRemoved,
		"shared_released": result.SharedReleased,
		"active":          result.Active,
	})
}
