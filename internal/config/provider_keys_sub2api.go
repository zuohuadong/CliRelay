package config

import "strings"

const (
	DefaultZhipuBaseURL          = "https://open.bigmodel.cn/api/coding/paas/v4"
	DefaultZhipuResponsesBaseURL = "https://open.bigmodel.cn/api/v1"
	DefaultZhipuAnthropicBaseURL = "https://open.bigmodel.cn/api/anthropic"
	DefaultDeepSeekBaseURL       = "https://api.deepseek.com"
	DefaultMiniMaxBaseURL        = "https://api.minimax.io/v1"
	DefaultTypeSafeBaseURL       = "https://api.typesafe.ai"

	APIProtocolAdaptive  = "adaptive"
	APIProtocolOpenAI    = "openai"
	APIProtocolResponses = "responses"
	APIProtocolAnthropic = "anthropic"
)

// Sub2APIModel defines a model name and optional alias for Zhipu, DeepSeek, MiniMax, and TypeSafe channels.
type Sub2APIModel struct {
	Name  string `yaml:"name" json:"name"`
	Alias string `yaml:"alias,omitempty" json:"alias,omitempty"`
}

func (m Sub2APIModel) GetName() string  { return m.Name }
func (m Sub2APIModel) GetAlias() string { return m.Alias }

// ZhipuKey defines a Zhipu GLM API key credential with multi-protocol routing support.
type ZhipuKey struct {
	ID             string            `yaml:"id,omitempty" json:"id,omitempty"`
	APIKey         string            `yaml:"api-key" json:"api-key"`
	Name           string            `yaml:"name,omitempty" json:"name,omitempty"`
	Priority       int               `yaml:"priority,omitempty" json:"priority,omitempty"`
	Prefix         string            `yaml:"prefix,omitempty" json:"prefix,omitempty"`
	BaseURL        string            `yaml:"base-url,omitempty" json:"base-url,omitempty"`
	APIProtocol    string            `yaml:"api-protocol,omitempty" json:"api-protocol,omitempty"`
	ProxyURL       string            `yaml:"proxy-url,omitempty" json:"proxy-url,omitempty"`
	ProxyID        string            `yaml:"proxy-id,omitempty" json:"proxy-id,omitempty"`
	Headers        map[string]string `yaml:"headers,omitempty" json:"headers,omitempty"`
	Models         []Sub2APIModel    `yaml:"models,omitempty" json:"models,omitempty"`
	ExcludedModels []string          `yaml:"excluded-models,omitempty" json:"excluded-models,omitempty"`
	DisableCooling *bool             `yaml:"disable-cooling,omitempty" json:"disable-cooling,omitempty"`
	Disabled       bool              `yaml:"disabled,omitempty" json:"disabled,omitempty"`
}

// DeepSeekKey defines a DeepSeek API key credential with Chat Completions and Anthropic routing support.
type DeepSeekKey struct {
	ID             string            `yaml:"id,omitempty" json:"id,omitempty"`
	APIKey         string            `yaml:"api-key" json:"api-key"`
	Name           string            `yaml:"name,omitempty" json:"name,omitempty"`
	Priority       int               `yaml:"priority,omitempty" json:"priority,omitempty"`
	Prefix         string            `yaml:"prefix,omitempty" json:"prefix,omitempty"`
	BaseURL        string            `yaml:"base-url,omitempty" json:"base-url,omitempty"`
	APIProtocol    string            `yaml:"api-protocol,omitempty" json:"api-protocol,omitempty"`
	ProxyURL       string            `yaml:"proxy-url,omitempty" json:"proxy-url,omitempty"`
	ProxyID        string            `yaml:"proxy-id,omitempty" json:"proxy-id,omitempty"`
	Headers        map[string]string `yaml:"headers,omitempty" json:"headers,omitempty"`
	Models         []Sub2APIModel    `yaml:"models,omitempty" json:"models,omitempty"`
	ExcludedModels []string          `yaml:"excluded-models,omitempty" json:"excluded-models,omitempty"`
	DisableCooling *bool             `yaml:"disable-cooling,omitempty" json:"disable-cooling,omitempty"`
	Disabled       bool              `yaml:"disabled,omitempty" json:"disabled,omitempty"`
}

// MiniMaxKey defines a MiniMax API key credential supporting text multi-protocol and image generation.
type MiniMaxKey struct {
	ID             string            `yaml:"id,omitempty" json:"id,omitempty"`
	APIKey         string            `yaml:"api-key" json:"api-key"`
	Name           string            `yaml:"name,omitempty" json:"name,omitempty"`
	Priority       int               `yaml:"priority,omitempty" json:"priority,omitempty"`
	Prefix         string            `yaml:"prefix,omitempty" json:"prefix,omitempty"`
	BaseURL        string            `yaml:"base-url,omitempty" json:"base-url,omitempty"`
	APIProtocol    string            `yaml:"api-protocol,omitempty" json:"api-protocol,omitempty"`
	ProxyURL       string            `yaml:"proxy-url,omitempty" json:"proxy-url,omitempty"`
	ProxyID        string            `yaml:"proxy-id,omitempty" json:"proxy-id,omitempty"`
	Headers        map[string]string `yaml:"headers,omitempty" json:"headers,omitempty"`
	Models         []Sub2APIModel    `yaml:"models,omitempty" json:"models,omitempty"`
	ExcludedModels []string          `yaml:"excluded-models,omitempty" json:"excluded-models,omitempty"`
	DisableCooling *bool             `yaml:"disable-cooling,omitempty" json:"disable-cooling,omitempty"`
	Disabled       bool              `yaml:"disabled,omitempty" json:"disabled,omitempty"`
}

// TypeSafeKey defines a TypeSafe / Jev API key credential serving POST /v1/systemone.
type TypeSafeKey struct {
	ID             string            `yaml:"id,omitempty" json:"id,omitempty"`
	APIKey         string            `yaml:"api-key" json:"api-key"`
	Name           string            `yaml:"name,omitempty" json:"name,omitempty"`
	Priority       int               `yaml:"priority,omitempty" json:"priority,omitempty"`
	Prefix         string            `yaml:"prefix,omitempty" json:"prefix,omitempty"`
	BaseURL        string            `yaml:"base-url,omitempty" json:"base-url,omitempty"`
	ProxyURL       string            `yaml:"proxy-url,omitempty" json:"proxy-url,omitempty"`
	ProxyID        string            `yaml:"proxy-id,omitempty" json:"proxy-id,omitempty"`
	Headers        map[string]string `yaml:"headers,omitempty" json:"headers,omitempty"`
	Models         []Sub2APIModel    `yaml:"models,omitempty" json:"models,omitempty"`
	ExcludedModels []string          `yaml:"excluded-models,omitempty" json:"excluded-models,omitempty"`
	DisableCooling *bool             `yaml:"disable-cooling,omitempty" json:"disable-cooling,omitempty"`
	Disabled       bool              `yaml:"disabled,omitempty" json:"disabled,omitempty"`
}

// NormalizeAPIProtocol normalizes wire protocol modes to canonical lowercase identifiers.
func NormalizeAPIProtocol(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "openai", "chat_completions", "chat-completions", "chat":
		return APIProtocolOpenAI
	case "responses", "openai-response", "openai_responses":
		return APIProtocolResponses
	case "anthropic", "claude", "messages":
		return APIProtocolAnthropic
	default:
		return APIProtocolAdaptive
	}
}

// NormalizeSub2APIModels trims and deduplicates model definitions while preserving declaration order.
func NormalizeSub2APIModels(models []Sub2APIModel) []Sub2APIModel {
	if len(models) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(models))
	out := make([]Sub2APIModel, 0, len(models))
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
		out = append(out, Sub2APIModel{Name: name, Alias: alias})
	}
	return out
}

func normalizeBaseURLWithDefault(raw, fallback string) string {
	trimmed := strings.TrimSuffix(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return fallback
	}
	return trimmed
}

func (cfg *Config) SanitizeZhipuKeys() {
	if cfg == nil || len(cfg.ZhipuKey) == 0 {
		return
	}
	seen := make(map[string]struct{}, len(cfg.ZhipuKey))
	out := make([]ZhipuKey, 0, len(cfg.ZhipuKey))
	for i := range cfg.ZhipuKey {
		e := cfg.ZhipuKey[i]
		e.APIKey = strings.TrimSpace(e.APIKey)
		if e.APIKey == "" {
			continue
		}
		e.Name = strings.TrimSpace(e.Name)
		e.Prefix = normalizeModelPrefix(e.Prefix)
		e.BaseURL = normalizeBaseURLWithDefault(e.BaseURL, DefaultZhipuBaseURL)
		e.APIProtocol = NormalizeAPIProtocol(e.APIProtocol)
		e.ProxyURL = strings.TrimSpace(e.ProxyURL)
		e.ProxyID = strings.TrimSpace(e.ProxyID)
		e.Headers = NormalizeHeaders(e.Headers)
		e.Models = NormalizeSub2APIModels(e.Models)
		e.ExcludedModels = NormalizeExcludedModels(e.ExcludedModels)
		key := e.APIKey + "\x00" + e.BaseURL + "\x00" + e.APIProtocol
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, e)
	}
	cfg.ZhipuKey = out
}

func (cfg *Config) SanitizeDeepSeekKeys() {
	if cfg == nil || len(cfg.DeepSeekKey) == 0 {
		return
	}
	seen := make(map[string]struct{}, len(cfg.DeepSeekKey))
	out := make([]DeepSeekKey, 0, len(cfg.DeepSeekKey))
	for i := range cfg.DeepSeekKey {
		e := cfg.DeepSeekKey[i]
		e.APIKey = strings.TrimSpace(e.APIKey)
		if e.APIKey == "" {
			continue
		}
		e.Name = strings.TrimSpace(e.Name)
		e.Prefix = normalizeModelPrefix(e.Prefix)
		e.BaseURL = normalizeBaseURLWithDefault(e.BaseURL, DefaultDeepSeekBaseURL)
		e.APIProtocol = NormalizeAPIProtocol(e.APIProtocol)
		e.ProxyURL = strings.TrimSpace(e.ProxyURL)
		e.ProxyID = strings.TrimSpace(e.ProxyID)
		e.Headers = NormalizeHeaders(e.Headers)
		e.Models = NormalizeSub2APIModels(e.Models)
		e.ExcludedModels = NormalizeExcludedModels(e.ExcludedModels)
		key := e.APIKey + "\x00" + e.BaseURL + "\x00" + e.APIProtocol
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, e)
	}
	cfg.DeepSeekKey = out
}

func (cfg *Config) SanitizeMiniMaxKeys() {
	if cfg == nil || len(cfg.MiniMaxKey) == 0 {
		return
	}
	seen := make(map[string]struct{}, len(cfg.MiniMaxKey))
	out := make([]MiniMaxKey, 0, len(cfg.MiniMaxKey))
	for i := range cfg.MiniMaxKey {
		e := cfg.MiniMaxKey[i]
		e.APIKey = strings.TrimSpace(e.APIKey)
		if e.APIKey == "" {
			continue
		}
		e.Name = strings.TrimSpace(e.Name)
		e.Prefix = normalizeModelPrefix(e.Prefix)
		e.BaseURL = normalizeBaseURLWithDefault(e.BaseURL, DefaultMiniMaxBaseURL)
		e.APIProtocol = NormalizeAPIProtocol(e.APIProtocol)
		e.ProxyURL = strings.TrimSpace(e.ProxyURL)
		e.ProxyID = strings.TrimSpace(e.ProxyID)
		e.Headers = NormalizeHeaders(e.Headers)
		e.Models = NormalizeSub2APIModels(e.Models)
		e.ExcludedModels = NormalizeExcludedModels(e.ExcludedModels)
		key := e.APIKey + "\x00" + e.BaseURL + "\x00" + e.APIProtocol
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, e)
	}
	cfg.MiniMaxKey = out
}

func (cfg *Config) SanitizeTypeSafeKeys() {
	if cfg == nil || len(cfg.TypeSafeKey) == 0 {
		return
	}
	seen := make(map[string]struct{}, len(cfg.TypeSafeKey))
	out := make([]TypeSafeKey, 0, len(cfg.TypeSafeKey))
	for i := range cfg.TypeSafeKey {
		e := cfg.TypeSafeKey[i]
		e.APIKey = strings.TrimSpace(e.APIKey)
		if e.APIKey == "" {
			continue
		}
		e.Name = strings.TrimSpace(e.Name)
		e.Prefix = normalizeModelPrefix(e.Prefix)
		e.BaseURL = normalizeBaseURLWithDefault(e.BaseURL, DefaultTypeSafeBaseURL)
		e.ProxyURL = strings.TrimSpace(e.ProxyURL)
		e.ProxyID = strings.TrimSpace(e.ProxyID)
		e.Headers = NormalizeHeaders(e.Headers)
		e.Models = NormalizeSub2APIModels(e.Models)
		e.ExcludedModels = NormalizeExcludedModels(e.ExcludedModels)
		key := e.APIKey + "\x00" + e.BaseURL
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, e)
	}
	cfg.TypeSafeKey = out
}
