// Package registry provides model definitions and lookup helpers for various AI providers.
// Static model metadata is stored in model_definitions_static_data.go.
package registry

import (
	"sort"
	"strings"
)

// GetStaticModelDefinitionsByChannel returns static model definitions for a given channel/provider.
// It returns nil when the channel is unknown.
//
// Supported channels:
//   - claude
//   - gemini
//   - vertex
//   - gemini-cli
//   - aistudio
//   - bedrock
//   - codex
//   - xai
//   - minimax (image models only)
//   - kimi
//   - opencode-go
//   - cline
//   - ollama-cloud
//   - commandcode
//   - antigravity (returns static overrides only)
//   - devin
func GetStaticModelDefinitionsByChannel(channel string) []*ModelInfo {
	key := strings.ToLower(strings.TrimSpace(channel))
	switch key {
	case "claude":
		return GetClaudeModels()
	case "bedrock":
		return GetBedrockModels()
	case "gemini", "gemini-interactions", "interactions":
		return GetGeminiModels()
	case "vertex":
		return GetGeminiVertexModels()
	case "gemini-cli":
		return GetGeminiCLIModels()
	case "aistudio":
		return GetAIStudioModels()
	case "codex":
		return GetOpenAIModels()
	case "xai", "x-ai", "grok":
		return GetXAIModels()
	case "zhipu", "glm":
		return GetZhipuModels()
	case "deepseek":
		return GetDeepSeekModels()
	case "minimax":
		return GetMiniMaxModels()
	case "typesafe", "jev":
		return GetTypeSafeModels()
	case "kimi", "kimi-ai":
		return GetKimiModels()
	case "opencode-go":
		return GetOpenCodeGoModels()
	case "cline":
		return GetClineModels()
	case "ollama-cloud":
		return GetOllamaCloudModels()
	case "commandcode":
		return GetCommandCodeModels()
	case "devin":
		return GetDevinModels()
	case "meta", "muse", "muse-code":
		return GetMetaModels()
	case "copilot", "github-copilot":
		return GetCopilotModels()
	case "google-ultra", "google-ai-ultra":
		return GetGoogleUltraModels()
	case "antigravity":
		cfg := GetAntigravityModelConfig()
		if len(cfg) == 0 {
			return nil
		}
		models := make([]*ModelInfo, 0, len(cfg))
		for modelID, entry := range cfg {
			if modelID == "" || entry == nil {
				continue
			}
			models = append(models, &ModelInfo{
				ID:                  modelID,
				Object:              "model",
				OwnedBy:             "antigravity",
				Type:                "antigravity",
				Thinking:            entry.Thinking,
				MaxCompletionTokens: entry.MaxCompletionTokens,
			})
		}
		sort.Slice(models, func(i, j int) bool {
			return strings.ToLower(models[i].ID) < strings.ToLower(models[j].ID)
		})
		return models
	default:
		return nil
	}
}

// LookupStaticModelInfo searches all static model definitions for a model by ID.
// Returns nil if no matching model is found.
func LookupStaticModelInfo(modelID string) *ModelInfo {
	if modelID == "" {
		return nil
	}

	allModels := [][]*ModelInfo{
		GetClaudeModels(),
		GetBedrockModels(),
		GetGeminiModels(),
		GetGeminiVertexModels(),
		GetGeminiCLIModels(),
		GetAIStudioModels(),
		GetOpenAIModels(),
		GetXAIModels(),
		GetMiniMaxModels(),
		GetKimiModels(),
		GetOpenCodeGoModels(),
		GetClineModels(),
		GetOllamaCloudModels(),
		GetDevinModels(),
		GetMetaModels(),
		GetCopilotModels(),
		GetGoogleUltraModels(),
		GetZhipuModels(),
		GetDeepSeekModels(),
		GetTypeSafeModels(),
	}
	for _, models := range allModels {
		for _, m := range models {
			if m != nil && m.ID == modelID {
				return m
			}
		}
	}

	// Check Antigravity static config
	if cfg := GetAntigravityModelConfig()[modelID]; cfg != nil {
		return &ModelInfo{
			ID:                  modelID,
			Thinking:            cfg.Thinking,
			MaxCompletionTokens: cfg.MaxCompletionTokens,
		}
	}

	return nil
}

// GetBedrockModels returns the Claude-family model definitions exposed through AWS Bedrock.
//
// Built from the static snapshot, not GetClaudeModels: the latest-generation ids
// (claude-opus-5, claude-fable-5-1, ...) are served by Anthropic's Claude Code
// OAuth surface and are not exposed through Bedrock, so advertising them here
// would list models the channel cannot serve.
func GetBedrockModels() []*ModelInfo {
	claudeModels := claudeStaticSnapshot()
	if len(claudeModels) == 0 {
		return nil
	}
	out := make([]*ModelInfo, 0, len(claudeModels))
	for _, model := range claudeModels {
		if model == nil {
			continue
		}
		clone := *model
		clone.OwnedBy = "aws"
		clone.Type = "bedrock"
		out = append(out, &clone)
	}
	return out
}
