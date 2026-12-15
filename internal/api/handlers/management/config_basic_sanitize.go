package management

import "github.com/router-for-me/CLIProxyAPI/v6/internal/config"

func maskProviderChannelsForAPI(copy *config.Config) {
	if copy == nil {
		return
	}

	for i := range copy.GeminiKey {
		copy.GeminiKey[i].APIKey = maskKey(copy.GeminiKey[i].APIKey)
		copy.GeminiKey[i].Name = maskName(copy.GeminiKey[i].Name)
		copy.GeminiKey[i].BaseURL = maskBaseURL(copy.GeminiKey[i].BaseURL)
		copy.GeminiKey[i].ProxyURL = maskBaseURL(copy.GeminiKey[i].ProxyURL)
		copy.GeminiKey[i].Models = nil
		copy.GeminiKey[i].ExcludedModels = nil
	}

	for i := range copy.InteractionsKey {
		copy.InteractionsKey[i].APIKey = maskKey(copy.InteractionsKey[i].APIKey)
		copy.InteractionsKey[i].Name = maskName(copy.InteractionsKey[i].Name)
		copy.InteractionsKey[i].BaseURL = maskBaseURL(copy.InteractionsKey[i].BaseURL)
		copy.InteractionsKey[i].ProxyURL = maskBaseURL(copy.InteractionsKey[i].ProxyURL)
		copy.InteractionsKey[i].Models = nil
		copy.InteractionsKey[i].ExcludedModels = nil
	}

	for i := range copy.ClaudeKey {
		copy.ClaudeKey[i].APIKey = maskKey(copy.ClaudeKey[i].APIKey)
		copy.ClaudeKey[i].Name = maskName(copy.ClaudeKey[i].Name)
		copy.ClaudeKey[i].BaseURL = maskBaseURL(copy.ClaudeKey[i].BaseURL)
		copy.ClaudeKey[i].ProxyURL = maskBaseURL(copy.ClaudeKey[i].ProxyURL)
		copy.ClaudeKey[i].Models = nil
		copy.ClaudeKey[i].ExcludedModels = nil
	}

	for i := range copy.CodexKey {
		copy.CodexKey[i].APIKey = maskKey(copy.CodexKey[i].APIKey)
		copy.CodexKey[i].Name = maskName(copy.CodexKey[i].Name)
		copy.CodexKey[i].BaseURL = maskBaseURL(copy.CodexKey[i].BaseURL)
		copy.CodexKey[i].ProxyURL = maskBaseURL(copy.CodexKey[i].ProxyURL)
		copy.CodexKey[i].Models = nil
		copy.CodexKey[i].ExcludedModels = nil
	}

	for i := range copy.XAIKey {
		copy.XAIKey[i].APIKey = maskKey(copy.XAIKey[i].APIKey)
		copy.XAIKey[i].Name = maskName(copy.XAIKey[i].Name)
		copy.XAIKey[i].BaseURL = maskBaseURL(copy.XAIKey[i].BaseURL)
		copy.XAIKey[i].ProxyURL = maskBaseURL(copy.XAIKey[i].ProxyURL)
		copy.XAIKey[i].Models = nil
		copy.XAIKey[i].ExcludedModels = nil
	}

	for i := range copy.ZhipuKey {
		copy.ZhipuKey[i].APIKey = maskKey(copy.ZhipuKey[i].APIKey)
		copy.ZhipuKey[i].Name = maskName(copy.ZhipuKey[i].Name)
		copy.ZhipuKey[i].BaseURL = maskBaseURL(copy.ZhipuKey[i].BaseURL)
		copy.ZhipuKey[i].ProxyURL = maskBaseURL(copy.ZhipuKey[i].ProxyURL)
		copy.ZhipuKey[i].Models = nil
		copy.ZhipuKey[i].ExcludedModels = nil
	}

	for i := range copy.DeepSeekKey {
		copy.DeepSeekKey[i].APIKey = maskKey(copy.DeepSeekKey[i].APIKey)
		copy.DeepSeekKey[i].Name = maskName(copy.DeepSeekKey[i].Name)
		copy.DeepSeekKey[i].BaseURL = maskBaseURL(copy.DeepSeekKey[i].BaseURL)
		copy.DeepSeekKey[i].ProxyURL = maskBaseURL(copy.DeepSeekKey[i].ProxyURL)
		copy.DeepSeekKey[i].Models = nil
		copy.DeepSeekKey[i].ExcludedModels = nil
	}

	for i := range copy.MiniMaxKey {
		copy.MiniMaxKey[i].APIKey = maskKey(copy.MiniMaxKey[i].APIKey)
		copy.MiniMaxKey[i].Name = maskName(copy.MiniMaxKey[i].Name)
		copy.MiniMaxKey[i].BaseURL = maskBaseURL(copy.MiniMaxKey[i].BaseURL)
		copy.MiniMaxKey[i].ProxyURL = maskBaseURL(copy.MiniMaxKey[i].ProxyURL)
		copy.MiniMaxKey[i].Models = nil
		copy.MiniMaxKey[i].ExcludedModels = nil
	}

	for i := range copy.TypeSafeKey {
		copy.TypeSafeKey[i].APIKey = maskKey(copy.TypeSafeKey[i].APIKey)
		copy.TypeSafeKey[i].Name = maskName(copy.TypeSafeKey[i].Name)
		copy.TypeSafeKey[i].BaseURL = maskBaseURL(copy.TypeSafeKey[i].BaseURL)
		copy.TypeSafeKey[i].ProxyURL = maskBaseURL(copy.TypeSafeKey[i].ProxyURL)
		copy.TypeSafeKey[i].Models = nil
		copy.TypeSafeKey[i].ExcludedModels = nil
	}

	for i := range copy.OpenCodeGoKey {
		copy.OpenCodeGoKey[i].APIKey = maskKey(copy.OpenCodeGoKey[i].APIKey)
		copy.OpenCodeGoKey[i].Name = maskName(copy.OpenCodeGoKey[i].Name)
		copy.OpenCodeGoKey[i].ProxyURL = maskBaseURL(copy.OpenCodeGoKey[i].ProxyURL)
		copy.OpenCodeGoKey[i].ExcludedModels = nil
	}

	for i := range copy.ClineKey {
		copy.ClineKey[i].APIKey = maskKey(copy.ClineKey[i].APIKey)
		copy.ClineKey[i].Name = maskName(copy.ClineKey[i].Name)
		copy.ClineKey[i].BaseURL = maskBaseURL(copy.ClineKey[i].BaseURL)
		copy.ClineKey[i].ProxyURL = maskBaseURL(copy.ClineKey[i].ProxyURL)
		copy.ClineKey[i].AuthCookie = maskKey(copy.ClineKey[i].AuthCookie)
		copy.ClineKey[i].ExcludedModels = nil
	}

	for i := range copy.OllamaCloudKey {
		copy.OllamaCloudKey[i].APIKey = maskKey(copy.OllamaCloudKey[i].APIKey)
		copy.OllamaCloudKey[i].Name = maskName(copy.OllamaCloudKey[i].Name)
		copy.OllamaCloudKey[i].BaseURL = maskBaseURL(copy.OllamaCloudKey[i].BaseURL)
		copy.OllamaCloudKey[i].ProxyURL = maskBaseURL(copy.OllamaCloudKey[i].ProxyURL)
		copy.OllamaCloudKey[i].AuthCookie = maskKey(copy.OllamaCloudKey[i].AuthCookie)
		copy.OllamaCloudKey[i].ExcludedModels = nil
	}

	for i := range copy.CommandCodeKey {
		copy.CommandCodeKey[i].APIKey = maskKey(copy.CommandCodeKey[i].APIKey)
		copy.CommandCodeKey[i].Name = maskName(copy.CommandCodeKey[i].Name)
		copy.CommandCodeKey[i].BaseURL = maskBaseURL(copy.CommandCodeKey[i].BaseURL)
		copy.CommandCodeKey[i].ProxyURL = maskBaseURL(copy.CommandCodeKey[i].ProxyURL)
		copy.CommandCodeKey[i].ExcludedModels = nil
	}

	for i := range copy.MetaKey {
		copy.MetaKey[i].APIKey = maskKey(copy.MetaKey[i].APIKey)
		copy.MetaKey[i].Name = maskName(copy.MetaKey[i].Name)
		copy.MetaKey[i].BaseURL = maskBaseURL(copy.MetaKey[i].BaseURL)
		copy.MetaKey[i].ProxyURL = maskBaseURL(copy.MetaKey[i].ProxyURL)
		copy.MetaKey[i].ExcludedModels = nil
	}

	for i := range copy.OpenAICompatibility {
		copy.OpenAICompatibility[i].Name = maskName(copy.OpenAICompatibility[i].Name)
		copy.OpenAICompatibility[i].BaseURL = maskBaseURL(copy.OpenAICompatibility[i].BaseURL)
		copy.OpenAICompatibility[i].Models = nil
		for j := range copy.OpenAICompatibility[i].APIKeyEntries {
			copy.OpenAICompatibility[i].APIKeyEntries[j].APIKey = maskKey(copy.OpenAICompatibility[i].APIKeyEntries[j].APIKey)
			copy.OpenAICompatibility[i].APIKeyEntries[j].ProxyURL = maskBaseURL(copy.OpenAICompatibility[i].APIKeyEntries[j].ProxyURL)
		}
	}

	for i := range copy.VertexCompatAPIKey {
		copy.VertexCompatAPIKey[i].APIKey = maskKey(copy.VertexCompatAPIKey[i].APIKey)
		copy.VertexCompatAPIKey[i].BaseURL = maskBaseURL(copy.VertexCompatAPIKey[i].BaseURL)
		copy.VertexCompatAPIKey[i].ProxyURL = maskBaseURL(copy.VertexCompatAPIKey[i].ProxyURL)
		copy.VertexCompatAPIKey[i].Models = nil
	}
}
