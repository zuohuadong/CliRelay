package registry

import "strings"

const (
	DefaultTypeSafeModelID                 = "jev-latest"
	TypeSafeJevInputPricePerMillionTokens  = 0.042
	TypeSafeJevOutputPricePerMillionTokens = 0.0
)

// BuiltInTokenPricingDefaults returns built-in fallback token pricing ($ per 1M tokens)
// for first-party channel models not published on OpenRouter (such as TypeSafe Jev).
func BuiltInTokenPricingDefaults(modelID string) (inputPerMillion, outputPerMillion float64, ok bool) {
	normalized := strings.ToLower(strings.TrimSpace(modelID))
	if idx := strings.LastIndex(normalized, "/"); idx >= 0 {
		normalized = normalized[idx+1:]
	}
	switch normalized {
	case DefaultTypeSafeModelID:
		return TypeSafeJevInputPricePerMillionTokens, TypeSafeJevOutputPricePerMillionTokens, true
	default:
		return 0, 0, false
	}
}

// GetZhipuModels returns the built-in Zhipu GLM model catalog aligned with Sub2API v0.2.29.
func GetZhipuModels() []*ModelInfo {
	return []*ModelInfo{
		{
			ID:                  "glm-5.4",
			Object:              "model",
			Created:             1796083200,
			OwnedBy:             "zhipu",
			Type:                "zhipu",
			DisplayName:         "GLM-5.4",
			Description:         "Zhipu GLM-5.4 flagship coding and agentic reasoning model",
			ContextLength:       200000,
			MaxCompletionTokens: 128000,
			Thinking:            &ThinkingSupport{ZeroAllowed: true, Levels: []string{"none", "low", "medium", "high", "xhigh"}},
		},
		{
			ID:                  "glm-5.3",
			Object:              "model",
			Created:             1790812800,
			OwnedBy:             "zhipu",
			Type:                "zhipu",
			DisplayName:         "GLM-5.3",
			Description:         "Zhipu GLM-5.3 high-capability coding and reasoning model",
			ContextLength:       200000,
			MaxCompletionTokens: 128000,
			Thinking:            &ThinkingSupport{ZeroAllowed: false, Levels: []string{"low", "high", "max"}},
		},
		{
			ID:                  "glm-5.3-flash",
			Object:              "model",
			Created:             1790812800,
			OwnedBy:             "zhipu",
			Type:                "zhipu",
			DisplayName:         "GLM-5.3-Flash",
			Description:         "Zhipu GLM-5.3-Flash low-latency reasoning model supporting low effort",
			ContextLength:       200000,
			MaxCompletionTokens: 65536,
			Thinking:            &ThinkingSupport{ZeroAllowed: true, Levels: []string{"none", "low", "high", "max"}},
		},
		{
			ID:                  "glm-5-turbo",
			Object:              "model",
			Created:             1785542400,
			OwnedBy:             "zhipu",
			Type:                "zhipu",
			DisplayName:         "GLM-5-Turbo",
			Description:         "Zhipu GLM-5-Turbo high-throughput coding model",
			ContextLength:       200000,
			MaxCompletionTokens: 65536,
		},
		{
			ID:                  "glm-4.7",
			Object:              "model",
			Created:             1775001600,
			OwnedBy:             "zhipu",
			Type:                "zhipu",
			DisplayName:         "GLM-4.7",
			Description:         "Zhipu GLM-4.7 general purpose and coding model",
			ContextLength:       200000,
			MaxCompletionTokens: 65536,
			Thinking:            &ThinkingSupport{ZeroAllowed: true, Levels: []string{"none", "low", "medium", "high"}},
		},
		{
			ID:                  "glm-4.5",
			Object:              "model",
			Created:             1753833600,
			OwnedBy:             "zhipu",
			Type:                "zhipu",
			DisplayName:         "GLM-4.5",
			Description:         "Zhipu GLM-4.5 general model",
			ContextLength:       131072,
			MaxCompletionTokens: 32768,
		},
		{
			ID:                  "glm-4.5-air",
			Object:              "model",
			Created:             1753833600,
			OwnedBy:             "zhipu",
			Type:                "zhipu",
			DisplayName:         "GLM-4.5-Air",
			Description:         "Zhipu GLM-4.5-Air lightweight fast model",
			ContextLength:       131072,
			MaxCompletionTokens: 32768,
		},
	}
}

// GetDeepSeekModels returns the built-in DeepSeek model catalog aligned with Sub2API v0.2.29.
func GetDeepSeekModels() []*ModelInfo {
	return []*ModelInfo{
		{
			ID:                  "deepseek-chat",
			Object:              "model",
			Created:             1764547200,
			OwnedBy:             "deepseek",
			Type:                "deepseek",
			DisplayName:         "DeepSeek Chat",
			Description:         "DeepSeek flagship non-thinking chat and tool-use model",
			ContextLength:       131072,
			MaxCompletionTokens: 8192,
		},
		{
			ID:                  "deepseek-reasoner",
			Object:              "model",
			Created:             1764547200,
			OwnedBy:             "deepseek",
			Type:                "deepseek",
			DisplayName:         "DeepSeek Reasoner",
			Description:         "DeepSeek reasoning model with multi-turn reasoning_content tool-call continuity",
			ContextLength:       131072,
			MaxCompletionTokens: 65536,
			Thinking:            &ThinkingSupport{Min: 1024, Max: 64000, ZeroAllowed: false, DynamicAllowed: true},
		},
		{
			ID:                  "deepseek-v4",
			Object:              "model",
			Created:             1788220800,
			OwnedBy:             "deepseek",
			Type:                "deepseek",
			DisplayName:         "DeepSeek V4",
			Description:         "DeepSeek V4 unified coding and reasoning model",
			ContextLength:       131072,
			MaxCompletionTokens: 65536,
			Thinking:            &ThinkingSupport{ZeroAllowed: true, Levels: []string{"none", "low", "medium", "high"}},
		},
		{
			ID:                  "deepseek-v4-pro",
			Object:              "model",
			Created:             1790812800,
			OwnedBy:             "deepseek",
			Type:                "deepseek",
			DisplayName:         "DeepSeek V4 Pro",
			Description:         "DeepSeek V4 Pro deep reasoning and software engineering model",
			ContextLength:       262144,
			MaxCompletionTokens: 65536,
			Thinking:            &ThinkingSupport{ZeroAllowed: false, Levels: []string{"low", "medium", "high"}},
		},
		{
			ID:                  "deepseek-v4.1-flash",
			Object:              "model",
			Created:             1793491200,
			OwnedBy:             "deepseek",
			Type:                "deepseek",
			DisplayName:         "DeepSeek V4.1 Flash",
			Description:         "DeepSeek V4.1 Flash low-latency coding and reasoning model",
			ContextLength:       131072,
			MaxCompletionTokens: 32768,
			Thinking:            &ThinkingSupport{ZeroAllowed: true, Levels: []string{"none", "low", "medium", "high"}},
		},
	}
}

// getMiniMaxChatModelDefinitions returns the MiniMax text/coding model catalog aligned with Sub2API v0.2.29.
func getMiniMaxChatModelDefinitions() []*ModelInfo {
	return []*ModelInfo{
		{
			ID:                  "MiniMax-M4",
			Object:              "model",
			Created:             1796083200,
			OwnedBy:             "minimax",
			Type:                "minimax",
			DisplayName:         "MiniMax M4",
			Description:         "MiniMax M4 flagship coding and reasoning model supporting max thinking effort",
			ContextLength:       1000000,
			MaxCompletionTokens: 128000,
			Thinking:            &ThinkingSupport{ZeroAllowed: true, Levels: []string{"none", "low", "medium", "high", "max"}},
		},
		{
			ID:                  "MiniMax-M2.7",
			Object:              "model",
			Created:             1788220800,
			OwnedBy:             "minimax",
			Type:                "minimax",
			DisplayName:         "MiniMax M2.7",
			Description:         "MiniMax M2.7 coding and agentic reasoning model",
			ContextLength:       204800,
			MaxCompletionTokens: 65536,
			Thinking:            &ThinkingSupport{ZeroAllowed: true, Levels: []string{"none", "low", "medium", "high"}},
		},
		{
			ID:                  "MiniMax-M2.5",
			Object:              "model",
			Created:             1777593600,
			OwnedBy:             "minimax",
			Type:                "minimax",
			DisplayName:         "MiniMax M2.5",
			Description:         "MiniMax M2.5 coding and general reasoning model",
			ContextLength:       204800,
			MaxCompletionTokens: 65536,
			Thinking:            &ThinkingSupport{ZeroAllowed: true, Levels: []string{"none", "low", "medium", "high"}},
		},
		{
			ID:                  "MiniMax-M2.5-highspeed",
			Object:              "model",
			Created:             1777593600,
			OwnedBy:             "minimax",
			Type:                "minimax",
			DisplayName:         "MiniMax M2.5 Highspeed",
			Description:         "MiniMax M2.5 low-latency high-throughput tier",
			ContextLength:       204800,
			MaxCompletionTokens: 65536,
		},
		{
			ID:                  "MiniMax-M2.1",
			Object:              "model",
			Created:             1767225600,
			OwnedBy:             "minimax",
			Type:                "minimax",
			DisplayName:         "MiniMax M2.1",
			Description:         "MiniMax M2.1 general model",
			ContextLength:       204800,
			MaxCompletionTokens: 65536,
		},
		{
			ID:                  "MiniMax-Text-01",
			Object:              "model",
			Created:             1736899200,
			OwnedBy:             "minimax",
			Type:                "minimax",
			DisplayName:         "MiniMax Text 01",
			Description:         "MiniMax long-context general text model",
			ContextLength:       1000000,
			MaxCompletionTokens: 65536,
		},
	}
}

// GetTypeSafeModels returns the TypeSafe / Jev model definitions for POST /v1/systemone.
func GetTypeSafeModels() []*ModelInfo {
	return []*ModelInfo{
		{
			ID:          DefaultTypeSafeModelID,
			Object:      "model",
			Created:     1793491200,
			OwnedBy:     "typesafe",
			Type:        "typesafe",
			DisplayName: "Jev Latest",
			Description: "TypeSafe Jev structured evaluation model (POST /v1/systemone only)",
		},
	}
}
