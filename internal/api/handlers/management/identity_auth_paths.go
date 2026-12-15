package management

import "strings"

func isTenantScopedManagementPath(path string) bool {
	if isTenantGovernancePath(path) {
		return true
	}
	relative := trimManagementPrefix(path)
	switch {
	case relative == "/dashboard-summary", relative == "/config":
		return true
	case strings.HasPrefix(relative, "/auth-files"),
		strings.HasPrefix(relative, "/content-moderation"),
		strings.HasPrefix(relative, "/loop-guard"),
		strings.HasPrefix(relative, "/identity-fingerprint"),
		strings.HasPrefix(relative, "/model-definitions/"),
		strings.HasPrefix(relative, "/image-generation"),
		strings.HasPrefix(relative, "/video-generation"),
		relative == "/vertex/import",
		strings.HasSuffix(relative, "-auth-url"),
		relative == "/oauth-callback",
		strings.HasPrefix(relative, "/oauth-import/"),
		relative == "/get-auth-status":
		return true
	case strings.HasPrefix(relative, "/api-keys"),
		strings.HasPrefix(relative, "/api-key-entries"),
		strings.HasPrefix(relative, "/api-key-permission-profiles"),
		strings.HasPrefix(relative, "/end-users"):
		return true
	case strings.HasPrefix(relative, "/gemini-api-key"),
		strings.HasPrefix(relative, "/claude-api-key"),
		strings.HasPrefix(relative, "/bedrock-api-key"),
		strings.HasPrefix(relative, "/opencode-go-api-key"),
		strings.HasPrefix(relative, "/cline-api-key"),
		strings.HasPrefix(relative, "/ollama-cloud-api-key"),
		strings.HasPrefix(relative, "/commandcode-api-key"),
		strings.HasPrefix(relative, "/meta-api-key"),
		strings.HasPrefix(relative, "/xai-api-key"),
		strings.HasPrefix(relative, "/interactions-api-key"),
		strings.HasPrefix(relative, "/zhipu-api-key"),
		strings.HasPrefix(relative, "/deepseek-api-key"),
		strings.HasPrefix(relative, "/minimax-api-key"),
		strings.HasPrefix(relative, "/typesafe-api-key"),
		strings.HasPrefix(relative, "/codex-api-key"),
		strings.HasPrefix(relative, "/vertex-api-key"),
		strings.HasPrefix(relative, "/openai-compatibility"),
		relative == "/oauth-model-alias",
		relative == "/codex-oauth-admission":
		return true
	case relative == "/models",
		relative == "/models/test",
		relative == "/models/configured-availability",
		relative == "/model-path-availability",
		strings.HasPrefix(relative, "/model-configs"),
		strings.HasPrefix(relative, "/model-openrouter-sync"),
		relative == "/model-owner-presets",
		relative == "/auth-group-model-owner-mappings",
		relative == "/model-pricing",
		relative == "/pricing-resync-jobs":
		return true
	case relative == "/channel-groups",
		relative == "/ccswitch-import-configs",
		relative == "/routing-config",
		relative == "/proxy-pool",
		strings.HasPrefix(relative, "/proxy-pool/"):
		return true
	case relative == "/alerts", strings.HasPrefix(relative, "/alerts/"),
		relative == "/billing", strings.HasPrefix(relative, "/billing/"):
		return true
	case relative == "/api-call", isV8TenantScopedPath(relative):
		return true
	case relative == "/usage/logs",
		(strings.HasSuffix(relative, "/content") || strings.HasSuffix(relative, "/egress")) && strings.HasPrefix(relative, "/usage/logs/"),
		relative == "/usage/chart-data",
		relative == "/usage/entity-stats",
		relative == "/usage/monitor/overview",
		relative == "/usage/monitor/realtime",
		relative == "/usage/monitor/in-flight",
		relative == "/usage/auth-file-group-trend",
		relative == "/usage/auth-file-trend",
		relative == "/usage/auth-file-quota-snapshot",
		relative == "/quota/reconcile",
		relative == "/quota/clear-status",
		relative == "/ai-accounts/status",
		relative == "/ai-accounts/pool-capacity",
		relative == "/ai-accounts/status-refresh",
		strings.HasPrefix(relative, "/ai-accounts/status-refresh/"):
		return true
	default:
		return false
	}
}
