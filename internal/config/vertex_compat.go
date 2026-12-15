package config

import "strings"

// VertexCompatKey represents the configuration for Vertex AI-compatible API keys.
type VertexCompatKey struct {
	ID                          string              `yaml:"id,omitempty" json:"id,omitempty"`
	APIKey                      string              `yaml:"api-key" json:"api-key"`
	Priority                    int                 `yaml:"priority,omitempty" json:"priority,omitempty"`
	DisableCooling              *bool               `yaml:"disable-cooling,omitempty" json:"disable-cooling,omitempty"`
	Prefix                      string              `yaml:"prefix,omitempty" json:"prefix,omitempty"`
	BaseURL                     string              `yaml:"base-url,omitempty" json:"base-url,omitempty"`
	ProxyURL                    string              `yaml:"proxy-url,omitempty" json:"proxy-url,omitempty"`
	ProxyID                     string              `yaml:"proxy-id,omitempty" json:"proxy-id,omitempty"`
	Headers                     map[string]string   `yaml:"headers,omitempty" json:"headers,omitempty"`
	StreamFunctionCallArguments bool                `yaml:"stream-function-call-arguments,omitempty" json:"stream-function-call-arguments,omitempty"`
	Models                      []VertexCompatModel `yaml:"models,omitempty" json:"models,omitempty"`
}

func (k VertexCompatKey) GetAPIKey() string  { return k.APIKey }
func (k VertexCompatKey) GetBaseURL() string { return k.BaseURL }

// VertexCompatModel represents a model configuration for Vertex compatibility.
type VertexCompatModel struct {
	Name             string `yaml:"name" json:"name"`
	Alias            string `yaml:"alias" json:"alias"`
	DisplayName      string `yaml:"display-name,omitempty" json:"display-name,omitempty"`
	MaxContextLength int    `yaml:"max-context-length,omitempty" json:"max-context-length,omitempty"`
}

func (m VertexCompatModel) GetName() string          { return m.Name }
func (m VertexCompatModel) GetAlias() string         { return m.Alias }
func (m VertexCompatModel) GetDisplayName() string   { return m.DisplayName }
func (m VertexCompatModel) GetMaxContextLength() int { return m.MaxContextLength }

// SanitizeVertexCompatKeys deduplicates and normalizes Vertex-compatible API key credentials.
func (cfg *Config) SanitizeVertexCompatKeys() {
	if cfg == nil {
		return
	}

	seen := make(map[string]struct{}, len(cfg.VertexCompatAPIKey))
	out := cfg.VertexCompatAPIKey[:0]
	for i := range cfg.VertexCompatAPIKey {
		entry := cfg.VertexCompatAPIKey[i]
		entry.APIKey = strings.TrimSpace(entry.APIKey)
		if entry.APIKey == "" {
			continue
		}
		entry.Prefix = normalizeModelPrefix(entry.Prefix)
		entry.BaseURL = strings.TrimSpace(entry.BaseURL)
		if entry.BaseURL == "" {
			continue
		}
		entry.ProxyURL = strings.TrimSpace(entry.ProxyURL)
		entry.ProxyID = strings.TrimSpace(entry.ProxyID)
		entry.Headers = NormalizeHeaders(entry.Headers)

		sanitizedModels := make([]VertexCompatModel, 0, len(entry.Models))
		for _, model := range entry.Models {
			model.Alias = strings.TrimSpace(model.Alias)
			model.Name = strings.TrimSpace(model.Name)
			model.DisplayName = strings.TrimSpace(model.DisplayName)
			if model.MaxContextLength < 0 {
				model.MaxContextLength = 0
			}
			if model.Alias != "" && model.Name != "" {
				sanitizedModels = append(sanitizedModels, model)
			}
		}
		entry.Models = sanitizedModels

		uniqueKey := entry.APIKey + "|" + entry.BaseURL
		if _, exists := seen[uniqueKey]; exists {
			continue
		}
		seen[uniqueKey] = struct{}{}
		out = append(out, entry)
	}
	cfg.VertexCompatAPIKey = out
}
