package api

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/api/middleware"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/codexlive"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/diagnostics"
	sdkaccess "github.com/router-for-me/CLIProxyAPI/v6/sdk/access"
)

func (s *Server) configureCodexLive(authMgrSetter bool) {
	if s == nil {
		return
	}
	var authMgr = s.handlers.AuthManager
	if s.codexLiveHandler == nil {
		s.codexLiveHandler = codexlive.NewHandler(
			authMgr,
			s.cfg,
			codexlive.WithTokenUsageRecorder(middleware.RecordTokenUsageForRequest),
		)
	} else {
		if authMgrSetter {
			s.codexLiveHandler.SetAuthManager(authMgr)
		}
		_ = s.codexLiveHandler.UpdateConfig(s.cfg)
	}
	if s.mgmt != nil && s.codexLiveHandler != nil {
		s.mgmt.SetCodexLiveStatusProvider(func() any {
			return s.codexLiveHandler.MediaRelayStatus()
		})
	}
}

func (s *Server) registerRealtimeAndLiveRoutes() {
	if s == nil || s.engine == nil || s.codexLiveHandler == nil {
		return
	}

	realtimeAuth := realtimeAuthMiddleware(s.accessManager, s.codexLiveHandler)
	standardAuth := realtimeStandardAuthMiddleware(s.accessManager)
	quotaStage := middleware.QuotaMiddleware()

	mountRealtimeGroup := func(group *gin.RouterGroup, routeStage gin.HandlerFunc) {
		group.POST("/live", realtimeAuth, routeStage, quotaStage, s.codexLiveHandler.Handle)
		group.GET("/live/:call_id", realtimeAuth, routeStage, quotaStage, func(c *gin.Context) {
			clearServerWriteDeadline(c)
			s.codexLiveHandler.HandleSideband(c)
		})

		group.GET("/realtime", realtimeAuth, routeStage, quotaStage, func(c *gin.Context) {
			clearServerWriteDeadline(c)
			s.codexLiveHandler.HandleRealtimeWebsocket(c)
		})
		group.POST("/realtime", realtimeAuth, routeStage, quotaStage, s.codexLiveHandler.Handle)
		group.POST("/realtime/calls", realtimeAuth, routeStage, quotaStage, s.codexLiveHandler.Handle)
		group.GET("/realtime/calls/:call_id", realtimeAuth, routeStage, quotaStage, func(c *gin.Context) {
			clearServerWriteDeadline(c)
			s.codexLiveHandler.HandleSideband(c)
		})
		group.POST("/realtime/client_secrets", standardAuth, routeStage, s.codexLiveHandler.CreateClientSecret)
		group.POST("/realtime/sessions", standardAuth, routeStage, s.codexLiveHandler.CreateLegacySession)
		group.POST("/realtime/transcription_sessions", standardAuth, routeStage, s.codexLiveHandler.HandleTranscriptionSession)
		group.GET("/realtime/translations", realtimeAuth, routeStage, s.codexLiveHandler.HandleTranslation)
		group.POST("/realtime/translations", realtimeAuth, routeStage, s.codexLiveHandler.HandleTranslation)
		group.POST("/realtime/translations/client_secrets", standardAuth, routeStage, s.codexLiveHandler.HandleTranslation)
		group.POST("/realtime/calls/:call_id/hangup", standardAuth, routeStage, s.codexLiveHandler.HandleHangup)
		group.POST("/realtime/calls/:call_id/accept", standardAuth, routeStage, s.codexLiveHandler.HandleSIPControl)
		group.POST("/realtime/calls/:call_id/reject", standardAuth, routeStage, s.codexLiveHandler.HandleSIPControl)
		group.POST("/realtime/calls/:call_id/refer", standardAuth, routeStage, s.codexLiveHandler.HandleSIPControl)
	}

	mountRealtimeGroup(s.engine.Group("/v1"), rewrittenGroupRoutingMiddleware(s.resolveRoute))
	mountRealtimeGroup(s.engine.Group("/:group/v1"), groupRoutingMiddleware(s.resolveRoute))
	mountRealtimeGroup(s.engine.Group("/backend-api/codex"), rewrittenGroupRoutingMiddleware(s.resolveRoute))
}

func realtimeStandardAuthMiddleware(accessManager *sdkaccess.Manager) gin.HandlerFunc {
	baseAuth := AuthMiddleware(accessManager)
	return func(c *gin.Context) {
		promoteWebSocketSubprotocolBearer(c)
		baseAuth(c)
	}
}

func realtimeAuthMiddleware(accessManager *sdkaccess.Manager, liveHandler *codexlive.Handler) gin.HandlerFunc {
	baseAuth := AuthMiddleware(accessManager)
	return func(c *gin.Context) {
		if liveHandler != nil && c != nil && c.Request != nil {
			cs, hasClientSecret, errAuth := liveHandler.AuthenticateClientSecret(c.Request)
			if hasClientSecret {
				if errAuth != nil {
					diagnostics.SetLocalError(c, http.StatusUnauthorized, "local_auth", "invalid_client_secret", "authentication_error", errAuth.Error())
					c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
						"error": gin.H{
							"message": errAuth.Error(),
							"type":    "invalid_request_error",
							"param":   nil,
							"code":    "invalid_api_key",
						},
					})
					return
				}
				c.Set(codexlive.ClientSecretSessionContextKey, cs.Session)
				c.Set(codexlive.ClientSecretPrincipalContextKey, cs.Principal)
				c.Set(codexlive.ClientSecretAuthContextKey, cs)
				principal := cs.IssuerPrincipal
				if principal == "" {
					principal = cs.Principal
				}
				provider := cs.IssuerProvider
				if provider == "" {
					provider = "realtime-client-secret"
				}
				c.Set("apiKey", principal)
				c.Set("accessProvider", provider)
				if cs.TenantID != "" {
					c.Set("tenantID", cs.TenantID)
				}
				if cs.APIKeyID != "" {
					c.Set(apiKeyIDContextKey, cs.APIKeyID)
				}
				meta := map[string]string{}
				if cs.APIKeyID != "" {
					meta["api-key-id"] = cs.APIKeyID
				}
				if cs.APIKeyName != "" {
					meta["api-key-name"] = cs.APIKeyName
				}
				if cs.EndUserID != "" {
					meta["end-user-id"] = cs.EndUserID
				}
				if len(meta) > 0 {
					c.Set("accessMetadata", meta)
				}
				diagnostics.SetAuth(c, provider, principal, cs.APIKeyID, cs.APIKeyName)
				diagnostics.SetTenant(c, cs.TenantID)
				c.Next()
				return
			}
		}
		promoteWebSocketSubprotocolBearer(c)
		baseAuth(c)
	}
}

func promoteWebSocketSubprotocolBearer(c *gin.Context) {
	if c == nil || c.Request == nil || strings.TrimSpace(c.Request.Header.Get("Authorization")) != "" {
		return
	}
	for _, headerVal := range c.Request.Header.Values("Sec-WebSocket-Protocol") {
		for _, proto := range strings.Split(headerVal, ",") {
			trimmed := strings.TrimSpace(proto)
			if token, ok := strings.CutPrefix(trimmed, "openai-insecure-api-key."); ok {
				token = strings.TrimSpace(token)
				if token != "" && !strings.HasPrefix(token, "ek_") {
					cloned := c.Request.Header.Clone()
					cloned.Set("Authorization", "Bearer "+token)
					c.Request.Header = cloned
					return
				}
			}
		}
	}
}
