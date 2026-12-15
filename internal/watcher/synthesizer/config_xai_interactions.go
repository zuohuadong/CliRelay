package synthesizer

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/watcher/diff"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

func (s *ConfigSynthesizer) synthesizeXAIKeys(ctx *SynthesisContext) []*coreauth.Auth {
	cfg := ctx.Config
	now := ctx.Now
	idGen := ctx.IDGenerator

	out := make([]*coreauth.Auth, 0, len(cfg.XAIKey))
	for i := range cfg.XAIKey {
		entry := cfg.XAIKey[i]
		key := strings.TrimSpace(entry.APIKey)
		if key == "" {
			continue
		}
		prefix := strings.TrimSpace(entry.Prefix)
		base := strings.TrimSpace(entry.BaseURL)
		if base == "" {
			base = config.DefaultXAIBaseURL
		}
		base = strings.TrimSuffix(base, "/")
		proxyURL := strings.TrimSpace(entry.ProxyURL)
		proxyID := strings.TrimSpace(entry.ProxyID)
		id, token := idGen.Next("xai:apikey", key, base, proxyURL)
		attrs := map[string]string{
			"source":       fmt.Sprintf("config:xai[%s]", token),
			"api_key":      key,
			"base_url":     base,
			"auth_kind":    "apikey",
			"using_api":    "true",
			"provider_key": "xai",
		}
		if entry.Priority != 0 {
			attrs["priority"] = strconv.Itoa(entry.Priority)
		}
		if entry.Websockets {
			attrs["websockets"] = "true"
		}
		if hash := diff.ComputeCodexModelsHash(entry.Models); hash != "" {
			attrs["models_hash"] = hash
		}
		addConfigHeadersToAttrs(entry.Headers, attrs)
		label := strings.TrimSpace(entry.Name)
		if label == "" {
			label = "xai-apikey"
		}
		addProviderBindingAttrs(attrs, "", entry.ID)
		addDisableCoolingAttr(attrs, entry.DisableCooling)
		a := &coreauth.Auth{
			ID:         id,
			Provider:   "xai",
			Label:      label,
			Prefix:     prefix,
			Status:     coreauth.StatusActive,
			ProxyURL:   proxyURL,
			ProxyID:    proxyID,
			Attributes: attrs,
			CreatedAt:  now,
			UpdatedAt:  now,
		}
		ApplyAuthExcludedModelsMeta(a, cfg, entry.ExcludedModels, "apikey")
		ApplyDisableAllModelsState(a, entry.ExcludedModels)
		out = append(out, a)
	}
	return out
}

func (s *ConfigSynthesizer) synthesizeInteractionsKeys(ctx *SynthesisContext) []*coreauth.Auth {
	cfg := ctx.Config
	now := ctx.Now
	idGen := ctx.IDGenerator

	out := make([]*coreauth.Auth, 0, len(cfg.InteractionsKey))
	for i := range cfg.InteractionsKey {
		entry := cfg.InteractionsKey[i]
		key := strings.TrimSpace(entry.APIKey)
		if key == "" {
			continue
		}
		prefix := strings.TrimSpace(entry.Prefix)
		base := strings.TrimSuffix(strings.TrimSpace(entry.BaseURL), "/")
		proxyURL := strings.TrimSpace(entry.ProxyURL)
		proxyID := strings.TrimSpace(entry.ProxyID)
		id, token := idGen.Next("gemini-interactions:apikey", key, base, proxyURL)
		attrs := map[string]string{
			"source":       fmt.Sprintf("config:interactions[%s]", token),
			"api_key":      key,
			"provider_key": "gemini-interactions",
		}
		if entry.Priority != 0 {
			attrs["priority"] = strconv.Itoa(entry.Priority)
		}
		if base != "" {
			attrs["base_url"] = base
		}
		if hash := diff.ComputeGeminiModelsHash(entry.Models); hash != "" {
			attrs["models_hash"] = hash
		}
		addConfigHeadersToAttrs(entry.Headers, attrs)
		label := strings.TrimSpace(entry.Name)
		if label == "" {
			label = "interactions-apikey"
		}
		addProviderBindingAttrs(attrs, "", entry.ID)
		addDisableCoolingAttr(attrs, entry.DisableCooling)
		a := &coreauth.Auth{
			ID:         id,
			Provider:   "gemini-interactions",
			Label:      label,
			Prefix:     prefix,
			Status:     coreauth.StatusActive,
			ProxyURL:   proxyURL,
			ProxyID:    proxyID,
			Attributes: attrs,
			CreatedAt:  now,
			UpdatedAt:  now,
		}
		ApplyAuthExcludedModelsMeta(a, cfg, entry.ExcludedModels, "apikey")
		ApplyDisableAllModelsState(a, entry.ExcludedModels)
		out = append(out, a)
	}
	return out
}
