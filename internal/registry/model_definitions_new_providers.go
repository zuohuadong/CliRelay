package registry

// GetMetaModels returns static model definitions for Meta Muse Code / Meta AI.
func GetMetaModels() []*ModelInfo {
	return []*ModelInfo{
		{
			ID:                  "muse-wonder-full",
			Object:              "model",
			OwnedBy:             "meta",
			Type:                "meta",
			DisplayName:         "Muse Wonder Full",
			ContextLength:       262144,
			MaxCompletionTokens: 65536,
			Thinking:            &ThinkingSupport{Levels: []string{"low", "medium", "high"}},
		},
		{
			ID:                  "muse-wonder",
			Object:              "model",
			OwnedBy:             "meta",
			Type:                "meta",
			DisplayName:         "Muse Wonder",
			ContextLength:       262144,
			MaxCompletionTokens: 65536,
			Thinking:            &ThinkingSupport{Levels: []string{"low", "medium", "high"}},
		},
		{
			ID:                  "muse-spark-1.3",
			Object:              "model",
			OwnedBy:             "meta",
			Type:                "meta",
			DisplayName:         "Muse Spark 1.3",
			ContextLength:       262144,
			MaxCompletionTokens: 65536,
			Thinking:            &ThinkingSupport{Levels: []string{"none", "low", "medium", "high"}},
		},
		{
			ID:                  "muse-ember-1.1",
			Object:              "model",
			OwnedBy:             "meta",
			Type:                "meta",
			DisplayName:         "Muse Ember 1.1",
			ContextLength:       262144,
			MaxCompletionTokens: 65536,
			Thinking:            &ThinkingSupport{Levels: []string{"none", "low", "medium", "high"}},
		},
	}
}

// GetCopilotModels returns static model definitions served through GitHub Copilot.
func GetCopilotModels() []*ModelInfo {
	return []*ModelInfo{
		{
			ID:                  "gpt-5",
			Object:              "model",
			OwnedBy:             "github-copilot",
			Type:                "copilot",
			DisplayName:         "GPT-5 (Copilot)",
			ContextLength:       400000,
			MaxCompletionTokens: 128000,
			Thinking:            &ThinkingSupport{Levels: []string{"none", "low", "medium", "high", "xhigh"}},
		},
		{
			ID:                  "gpt-5.3-codex",
			Object:              "model",
			OwnedBy:             "github-copilot",
			Type:                "copilot",
			DisplayName:         "GPT-5.3 Codex (Copilot)",
			ContextLength:       400000,
			MaxCompletionTokens: 128000,
			Thinking:            &ThinkingSupport{Levels: []string{"low", "medium", "high", "xhigh"}},
		},
		{
			ID:                  "gpt-4.1",
			Object:              "model",
			OwnedBy:             "github-copilot",
			Type:                "copilot",
			DisplayName:         "GPT-4.1 (Copilot)",
			ContextLength:       128000,
			MaxCompletionTokens: 32768,
		},
		{
			ID:                  "claude-sonnet-4.6",
			Object:              "model",
			OwnedBy:             "github-copilot",
			Type:                "copilot",
			DisplayName:         "Claude Sonnet 4.6 (Copilot)",
			ContextLength:       200000,
			MaxCompletionTokens: 64000,
			Thinking:            &ThinkingSupport{Min: 1024, Max: 64000, ZeroAllowed: true, DynamicAllowed: false},
		},
		{
			ID:                  "claude-opus-4.6",
			Object:              "model",
			OwnedBy:             "github-copilot",
			Type:                "copilot",
			DisplayName:         "Claude Opus 4.6 (Copilot)",
			ContextLength:       200000,
			MaxCompletionTokens: 64000,
			Thinking:            &ThinkingSupport{Min: 1024, Max: 64000, ZeroAllowed: true, DynamicAllowed: false},
		},
		{
			ID:                  "gemini-2.5-pro",
			Object:              "model",
			OwnedBy:             "github-copilot",
			Type:                "copilot",
			DisplayName:         "Gemini 2.5 Pro (Copilot)",
			ContextLength:       1048576,
			MaxCompletionTokens: 65536,
			Thinking:            &ThinkingSupport{Min: 128, Max: 32768, ZeroAllowed: false, DynamicAllowed: true},
		},
	}
}

// GetGoogleUltraModels returns static model definitions for Google AI Ultra per-user quota credentials.
func GetGoogleUltraModels() []*ModelInfo {
	geminiModels := GetGeminiModels()
	if len(geminiModels) == 0 {
		return nil
	}
	out := make([]*ModelInfo, 0, len(geminiModels))
	for _, m := range geminiModels {
		if m == nil {
			continue
		}
		clone := *m
		clone.OwnedBy = "google-ultra"
		clone.Type = "google-ultra"
		out = append(out, &clone)
	}
	return out
}
