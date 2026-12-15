package config

import "strings"

const DefaultXAIBaseURL = "https://api.x.ai/v1"

// SanitizeXAIKeys deduplicates and normalizes xAI API key credentials.
// Codex-only capabilities (AlphaSearch) are cleared so shared CodexKey fields
// never activate unsupported Codex endpoints on xAI channels.
func (cfg *Config) SanitizeXAIKeys() {
	if cfg == nil || len(cfg.XAIKey) == 0 {
		return
	}
	seen := make(map[string]struct{}, len(cfg.XAIKey))
	out := make([]XAIKey, 0, len(cfg.XAIKey))
	for i := range cfg.XAIKey {
		entry := cfg.XAIKey[i]
		entry.APIKey = strings.TrimSpace(entry.APIKey)
		if entry.APIKey == "" {
			continue
		}
		entry.Name = strings.TrimSpace(entry.Name)
		entry.Prefix = normalizeModelPrefix(entry.Prefix)
		entry.BaseURL = normalizeXAIBaseURL(entry.BaseURL)
		entry.AlphaSearch = false
		entry.ProxyURL = strings.TrimSpace(entry.ProxyURL)
		entry.ProxyID = strings.TrimSpace(entry.ProxyID)
		entry.Headers = NormalizeHeaders(entry.Headers)
		entry.Models = NormalizeCodexModels(entry.Models)
		entry.ExcludedModels = NormalizeExcludedModels(entry.ExcludedModels)
		seenKey := entry.APIKey + "\x00" + entry.BaseURL
		if _, exists := seen[seenKey]; exists {
			continue
		}
		seen[seenKey] = struct{}{}
		out = append(out, entry)
	}
	cfg.XAIKey = out
}

// SanitizeInteractionsKeys deduplicates and normalizes native Google Interactions API keys.
func (cfg *Config) SanitizeInteractionsKeys() {
	if cfg == nil || len(cfg.InteractionsKey) == 0 {
		return
	}
	seen := make(map[string]struct{}, len(cfg.InteractionsKey))
	out := make([]GeminiKey, 0, len(cfg.InteractionsKey))
	for i := range cfg.InteractionsKey {
		entry := cfg.InteractionsKey[i]
		entry.APIKey = strings.TrimSpace(entry.APIKey)
		if entry.APIKey == "" {
			continue
		}
		entry.Name = strings.TrimSpace(entry.Name)
		entry.Prefix = normalizeModelPrefix(entry.Prefix)
		entry.BaseURL = strings.TrimSuffix(strings.TrimSpace(entry.BaseURL), "/")
		entry.ProxyURL = strings.TrimSpace(entry.ProxyURL)
		entry.ProxyID = strings.TrimSpace(entry.ProxyID)
		entry.Headers = NormalizeHeaders(entry.Headers)
		entry.Models = NormalizeGeminiModels(entry.Models)
		entry.ExcludedModels = NormalizeExcludedModels(entry.ExcludedModels)
		seenKey := entry.APIKey + "\x00" + entry.BaseURL
		if _, exists := seen[seenKey]; exists {
			continue
		}
		seen[seenKey] = struct{}{}
		out = append(out, entry)
	}
	cfg.InteractionsKey = out
}

func NormalizeCodexModels(models []CodexModel) []CodexModel {
	if len(models) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(models))
	out := make([]CodexModel, 0, len(models))
	for i := range models {
		name := strings.TrimSpace(models[i].Name)
		if name == "" {
			continue
		}
		alias := strings.TrimSpace(models[i].Alias)
		key := strings.ToLower(name) + "\x00" + strings.ToLower(alias)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, CodexModel{Name: name, Alias: alias})
	}
	return out
}

func NormalizeGeminiModels(models []GeminiModel) []GeminiModel {
	if len(models) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(models))
	out := make([]GeminiModel, 0, len(models))
	for i := range models {
		name := strings.TrimSpace(models[i].Name)
		if name == "" {
			continue
		}
		alias := strings.TrimSpace(models[i].Alias)
		key := strings.ToLower(name) + "\x00" + strings.ToLower(alias)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, GeminiModel{Name: name, Alias: alias})
	}
	return out
}

func normalizeXAIBaseURL(baseURL string) string {
	base := strings.TrimSpace(baseURL)
	if base == "" {
		return DefaultXAIBaseURL
	}
	return strings.TrimSuffix(base, "/")
}
