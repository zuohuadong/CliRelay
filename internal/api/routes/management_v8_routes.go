package routes

import (
	"github.com/gin-gonic/gin"
	managementhandlers "github.com/router-for-me/CLIProxyAPI/v6/internal/api/handlers/management"
)

// registerManagementV8FacadeRoutes exposes the upstream /v8/management facade
// over CliRelay's existing management handlers while keeping /v0/management
// 100% intact for codeProxy and multi-tenant extensions.
func registerManagementV8FacadeRoutes(group *gin.RouterGroup, h *managementhandlers.Handler) {
	// Server identity & release version
	group.GET("/server/server-id", h.GetServerID)
	group.GET("/server/latest-version", h.GetLatestVersion)

	// Configuration & strong ETag / If-Match
	group.GET("/config", h.GetConfig)
	group.GET("/config.yaml", h.GetConfigYAML)
	group.PUT("/config.yaml", h.PutConfigYAML)

	// Operational requests & routing
	group.POST("/requests/api-call", h.APITools().APICall)
	group.POST("/routing/cooldown/reset", h.PostQuotaClearStatus)
	group.DELETE("/routing/session-affinity", h.DeleteSessionAffinity)
	group.GET("/routing/model-definitions/:channel", h.GetStaticModelDefinitions)

	// Observability logs
	group.GET("/observability/logs", h.GetLogs)
	group.DELETE("/observability/logs", h.DeleteLogs)
	group.GET("/observability/logs/errors", h.GetRequestErrorLogs)
	group.GET("/observability/logs/errors/:name", h.DownloadRequestErrorLog)
	group.GET("/observability/logs/requests/:id", h.GetRequestLogByID)

	// Managed credentials
	group.GET("/credentials", h.ListAuthFiles)
	group.POST("/credentials", h.UploadAuthFile)
	group.DELETE("/credentials", h.DeleteAuthFile)
	group.GET("/credentials/models", h.GetAuthFileModels)
	group.GET("/credentials/download", h.DownloadAuthFile)
	group.PATCH("/credentials/status", h.PatchAuthFileStatus)
	group.PATCH("/credentials/fields", h.PatchAuthFileFields)
	group.POST("/credentials/refresh", h.PostAIAccountStatusRefresh)
	group.POST("/credentials/verify", h.PostAuthFileVerify)

	// Unified OAuth & SIWC binding
	group.POST("/oauth/import", h.ImportOAuthV8)
	group.GET("/oauth/auth-url", h.RequestOAuthURLV8)
	group.POST("/oauth/auth-url", h.RequestOAuthURLV8)
	group.POST("/oauth/siwc/bind", h.StartSIWCBind)
	group.GET("/oauth/siwc/status", h.GetSIWCStatus)
	group.GET("/oauth/status", h.GetAuthStatus)
	group.DELETE("/oauth/session", h.CancelOAuthSession)
	group.POST("/oauth/callback", h.PostOAuthCallback)
}
