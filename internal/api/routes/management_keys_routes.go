package routes

import (
	"github.com/gin-gonic/gin"
	managementhandlers "github.com/router-for-me/CLIProxyAPI/v6/internal/api/handlers/management"
)

func registerManagementAPIKeyRoutes(group *gin.RouterGroup, h *managementhandlers.Handler) {
	keys := h.ProviderKeys()
	group.GET("/api-keys", h.GetAPIKeys)
	group.PUT("/api-keys", h.PutAPIKeys)
	group.PATCH("/api-keys", h.PatchAPIKeys)
	group.DELETE("/api-keys", h.DeleteAPIKeys)

	group.GET("/api-key-permission-profiles", h.GetAPIKeyPermissionProfiles)
	group.PUT("/api-key-permission-profiles", h.PutAPIKeyPermissionProfiles)

	group.GET("/api-key-entries", h.GetAPIKeyEntries)
	group.PUT("/api-key-entries", h.PutAPIKeyEntries)
	group.PATCH("/api-key-entries", h.PatchAPIKeyEntry)
	group.DELETE("/api-key-entries", h.DeleteAPIKeyEntry)
	group.POST("/api-key-entries/daily-spending/reset", h.ResetAPIKeyDailySpending)
	group.POST("/api-key-entries/period-spending/reset", h.ResetAPIKeyPeriodSpending)
	group.GET("/api-key-entries/daily-spending/reset-history", h.GetAPIKeyDailySpendingResetHistory)

	group.GET("/gemini-api-key", keys.GetGeminiKeys)
	group.PUT("/gemini-api-key", keys.PutGeminiKeys)
	group.PATCH("/gemini-api-key", keys.PatchGeminiKey)
	group.DELETE("/gemini-api-key", keys.DeleteGeminiKey)

	group.GET("/interactions-api-key", keys.GetInteractionsKeys)
	group.PUT("/interactions-api-key", keys.PutInteractionsKeys)
	group.PATCH("/interactions-api-key", keys.PatchInteractionsKey)
	group.DELETE("/interactions-api-key", keys.DeleteInteractionsKey)
}

func registerManagementProviderRoutes(group *gin.RouterGroup, h *managementhandlers.Handler) {
	keys := h.ProviderKeys()
	group.GET("/claude-api-key", keys.GetClaudeKeys)
	group.PUT("/claude-api-key", keys.PutClaudeKeys)
	group.PATCH("/claude-api-key", keys.PatchClaudeKey)
	group.DELETE("/claude-api-key", keys.DeleteClaudeKey)

	group.GET("/bedrock-api-key", keys.GetBedrockKeys)
	group.PUT("/bedrock-api-key", keys.PutBedrockKeys)
	group.PATCH("/bedrock-api-key", keys.PatchBedrockKey)
	group.DELETE("/bedrock-api-key", keys.DeleteBedrockKey)

	group.GET("/opencode-go-api-key", keys.GetOpenCodeGoKeys)
	group.PUT("/opencode-go-api-key", keys.PutOpenCodeGoKeys)
	group.PATCH("/opencode-go-api-key", keys.PatchOpenCodeGoKey)
	group.DELETE("/opencode-go-api-key", keys.DeleteOpenCodeGoKey)
	group.POST("/opencode-go-api-key/usage", h.QueryOpenCodeGoUsage)

	group.GET("/cline-api-key", keys.GetClineKeys)
	group.PUT("/cline-api-key", keys.PutClineKeys)
	group.PATCH("/cline-api-key", keys.PatchClineKey)
	group.DELETE("/cline-api-key", keys.DeleteClineKey)
	group.POST("/cline-api-key/usage", h.QueryClineUsage)

	group.GET("/ollama-cloud-api-key", keys.GetOllamaCloudKeys)
	group.PUT("/ollama-cloud-api-key", keys.PutOllamaCloudKeys)
	group.PATCH("/ollama-cloud-api-key", keys.PatchOllamaCloudKey)
	group.DELETE("/ollama-cloud-api-key", keys.DeleteOllamaCloudKey)
	group.POST("/ollama-cloud-api-key/usage", h.QueryOllamaCloudUsage)

	group.GET("/commandcode-api-key", keys.GetCommandCodeKeys)
	group.PUT("/commandcode-api-key", keys.PutCommandCodeKeys)
	group.PATCH("/commandcode-api-key", keys.PatchCommandCodeKey)
	group.DELETE("/commandcode-api-key", keys.DeleteCommandCodeKey)
	group.POST("/commandcode-api-key/usage", h.QueryCommandCodeUsage)

	group.GET("/meta-api-key", keys.GetMetaKeys)
	group.PUT("/meta-api-key", keys.PutMetaKeys)
	group.PATCH("/meta-api-key", keys.PatchMetaKey)
	group.DELETE("/meta-api-key", keys.DeleteMetaKey)

	group.GET("/xai-api-key", keys.GetXAIKeys)
	group.PUT("/xai-api-key", keys.PutXAIKeys)
	group.PATCH("/xai-api-key", keys.PatchXAIKey)
	group.DELETE("/xai-api-key", keys.DeleteXAIKey)

	group.GET("/zhipu-api-key", keys.GetZhipuKeys)
	group.PUT("/zhipu-api-key", keys.PutZhipuKeys)
	group.PATCH("/zhipu-api-key", keys.PatchZhipuKey)
	group.DELETE("/zhipu-api-key", keys.DeleteZhipuKey)

	group.GET("/deepseek-api-key", keys.GetDeepSeekKeys)
	group.PUT("/deepseek-api-key", keys.PutDeepSeekKeys)
	group.PATCH("/deepseek-api-key", keys.PatchDeepSeekKey)
	group.DELETE("/deepseek-api-key", keys.DeleteDeepSeekKey)

	group.GET("/minimax-api-key", keys.GetMiniMaxKeys)
	group.PUT("/minimax-api-key", keys.PutMiniMaxKeys)
	group.PATCH("/minimax-api-key", keys.PatchMiniMaxKey)
	group.DELETE("/minimax-api-key", keys.DeleteMiniMaxKey)

	group.GET("/typesafe-api-key", keys.GetTypeSafeKeys)
	group.PUT("/typesafe-api-key", keys.PutTypeSafeKeys)
	group.PATCH("/typesafe-api-key", keys.PatchTypeSafeKey)
	group.DELETE("/typesafe-api-key", keys.DeleteTypeSafeKey)

	group.GET("/codex-api-key", keys.GetCodexKeys)
	group.PUT("/codex-api-key", keys.PutCodexKeys)
	group.PATCH("/codex-api-key", keys.PatchCodexKey)
	group.DELETE("/codex-api-key", keys.DeleteCodexKey)

	group.GET("/openai-compatibility", keys.GetOpenAICompat)
	group.PUT("/openai-compatibility", keys.PutOpenAICompat)
	group.PATCH("/openai-compatibility", keys.PatchOpenAICompat)
	group.DELETE("/openai-compatibility", keys.DeleteOpenAICompat)

	group.GET("/vertex-api-key", keys.GetVertexCompatKeys)
	group.PUT("/vertex-api-key", keys.PutVertexCompatKeys)
	group.PATCH("/vertex-api-key", keys.PatchVertexCompatKey)
	group.DELETE("/vertex-api-key", keys.DeleteVertexCompatKey)

	group.GET("/providers/shared", keys.GetSharedProviders)
	group.PUT("/providers/:kind/:id/sharing", keys.PutProviderSharing)

	group.GET("/oauth-excluded-models", keys.GetOAuthExcludedModels)
	group.PUT("/oauth-excluded-models", keys.PutOAuthExcludedModels)
	group.PATCH("/oauth-excluded-models", keys.PatchOAuthExcludedModels)
	group.DELETE("/oauth-excluded-models", keys.DeleteOAuthExcludedModels)

	group.GET("/oauth-model-alias", keys.GetOAuthModelAlias)
	group.PUT("/oauth-model-alias", keys.PutOAuthModelAlias)
	group.PATCH("/oauth-model-alias", keys.PatchOAuthModelAlias)
	group.DELETE("/oauth-model-alias", keys.DeleteOAuthModelAlias)
}
