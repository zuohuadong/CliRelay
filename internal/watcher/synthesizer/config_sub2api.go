package synthesizer

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/watcher/diff"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

type sub2apiSynthInput struct {
	provider       string
	defaultLabel   string
	defaultBaseURL string
	id             string
	apiKey         string
	name           string
	prefix         string
	baseURL        string
	apiProtocol    string
	hasProtocol    bool
	priority       int
	proxyURL       string
	proxyID        string
	headers        map[string]string
	models         []config.Sub2APIModel
	excludedModels []string
	disableCooling *bool
	disabled       bool
}

func synthesizeSub2APIEntry(ctx *SynthesisContext, in sub2apiSynthInput) *coreauth.Auth {
	key := strings.TrimSpace(in.apiKey)
	if key == "" {
		return nil
	}
	base := strings.TrimSuffix(strings.TrimSpace(in.baseURL), "/")
	if base == "" {
		base = in.defaultBaseURL
	}
	protocol := ""
	if in.hasProtocol {
		protocol = config.NormalizeAPIProtocol(in.apiProtocol)
	}
	proxyURL := strings.TrimSpace(in.proxyURL)
	proxyID := strings.TrimSpace(in.proxyID)
	id, token := ctx.IDGenerator.Next(in.provider+":apikey", key, base, protocol, proxyURL)
	attrs := map[string]string{
		"source":       fmt.Sprintf("config:%s[%s]", in.provider, token),
		"api_key":      key,
		"base_url":     base,
		"auth_kind":    "apikey",
		"provider_key": in.provider,
	}
	if protocol != "" {
		attrs["api_protocol"] = protocol
	}
	if in.priority != 0 {
		attrs["priority"] = strconv.Itoa(in.priority)
	}
	if hash := diff.ComputeSub2APIModelsHash(in.models); hash != "" {
		attrs["models_hash"] = hash
	}
	addConfigHeadersToAttrs(in.headers, attrs)
	label := strings.TrimSpace(in.name)
	if label == "" {
		label = in.defaultLabel
	}
	addProviderBindingAttrs(attrs, "", in.id)
	addDisableCoolingAttr(attrs, in.disableCooling)

	status := coreauth.StatusActive
	if in.disabled {
		status = coreauth.StatusDisabled
	}
	a := &coreauth.Auth{
		ID:         id,
		Provider:   in.provider,
		Label:      label,
		Prefix:     strings.TrimSpace(in.prefix),
		Status:     status,
		Disabled:   in.disabled,
		ProxyURL:   proxyURL,
		ProxyID:    proxyID,
		Attributes: attrs,
		CreatedAt:  ctx.Now,
		UpdatedAt:  ctx.Now,
	}
	ApplyAuthExcludedModelsMeta(a, ctx.Config, in.excludedModels, "apikey")
	if !in.disabled {
		ApplyDisableAllModelsState(a, in.excludedModels)
	}
	return a
}

func (s *ConfigSynthesizer) synthesizeZhipuKeys(ctx *SynthesisContext) []*coreauth.Auth {
	out := make([]*coreauth.Auth, 0, len(ctx.Config.ZhipuKey))
	for i := range ctx.Config.ZhipuKey {
		e := ctx.Config.ZhipuKey[i]
		if a := synthesizeSub2APIEntry(ctx, sub2apiSynthInput{
			provider:       "zhipu",
			defaultLabel:   "zhipu-apikey",
			defaultBaseURL: config.DefaultZhipuBaseURL,
			id:             e.ID,
			apiKey:         e.APIKey,
			name:           e.Name,
			prefix:         e.Prefix,
			baseURL:        e.BaseURL,
			apiProtocol:    e.APIProtocol,
			hasProtocol:    true,
			priority:       e.Priority,
			proxyURL:       e.ProxyURL,
			proxyID:        e.ProxyID,
			headers:        e.Headers,
			models:         e.Models,
			excludedModels: e.ExcludedModels,
			disableCooling: e.DisableCooling,
			disabled:       e.Disabled,
		}); a != nil {
			out = append(out, a)
		}
	}
	return out
}

func (s *ConfigSynthesizer) synthesizeDeepSeekKeys(ctx *SynthesisContext) []*coreauth.Auth {
	out := make([]*coreauth.Auth, 0, len(ctx.Config.DeepSeekKey))
	for i := range ctx.Config.DeepSeekKey {
		e := ctx.Config.DeepSeekKey[i]
		if a := synthesizeSub2APIEntry(ctx, sub2apiSynthInput{
			provider:       "deepseek",
			defaultLabel:   "deepseek-apikey",
			defaultBaseURL: config.DefaultDeepSeekBaseURL,
			id:             e.ID,
			apiKey:         e.APIKey,
			name:           e.Name,
			prefix:         e.Prefix,
			baseURL:        e.BaseURL,
			apiProtocol:    e.APIProtocol,
			hasProtocol:    true,
			priority:       e.Priority,
			proxyURL:       e.ProxyURL,
			proxyID:        e.ProxyID,
			headers:        e.Headers,
			models:         e.Models,
			excludedModels: e.ExcludedModels,
			disableCooling: e.DisableCooling,
			disabled:       e.Disabled,
		}); a != nil {
			out = append(out, a)
		}
	}
	return out
}

func (s *ConfigSynthesizer) synthesizeMiniMaxKeys(ctx *SynthesisContext) []*coreauth.Auth {
	out := make([]*coreauth.Auth, 0, len(ctx.Config.MiniMaxKey))
	for i := range ctx.Config.MiniMaxKey {
		e := ctx.Config.MiniMaxKey[i]
		if a := synthesizeSub2APIEntry(ctx, sub2apiSynthInput{
			provider:       "minimax",
			defaultLabel:   "minimax-apikey",
			defaultBaseURL: config.DefaultMiniMaxBaseURL,
			id:             e.ID,
			apiKey:         e.APIKey,
			name:           e.Name,
			prefix:         e.Prefix,
			baseURL:        e.BaseURL,
			apiProtocol:    e.APIProtocol,
			hasProtocol:    true,
			priority:       e.Priority,
			proxyURL:       e.ProxyURL,
			proxyID:        e.ProxyID,
			headers:        e.Headers,
			models:         e.Models,
			excludedModels: e.ExcludedModels,
			disableCooling: e.DisableCooling,
			disabled:       e.Disabled,
		}); a != nil {
			out = append(out, a)
		}
	}
	return out
}

func (s *ConfigSynthesizer) synthesizeTypeSafeKeys(ctx *SynthesisContext) []*coreauth.Auth {
	out := make([]*coreauth.Auth, 0, len(ctx.Config.TypeSafeKey))
	for i := range ctx.Config.TypeSafeKey {
		e := ctx.Config.TypeSafeKey[i]
		if a := synthesizeSub2APIEntry(ctx, sub2apiSynthInput{
			provider:       "typesafe",
			defaultLabel:   "typesafe-apikey",
			defaultBaseURL: config.DefaultTypeSafeBaseURL,
			id:             e.ID,
			apiKey:         e.APIKey,
			name:           e.Name,
			prefix:         e.Prefix,
			baseURL:        e.BaseURL,
			hasProtocol:    false,
			priority:       e.Priority,
			proxyURL:       e.ProxyURL,
			proxyID:        e.ProxyID,
			headers:        e.Headers,
			models:         e.Models,
			excludedModels: e.ExcludedModels,
			disableCooling: e.DisableCooling,
			disabled:       e.Disabled,
		}); a != nil {
			out = append(out, a)
		}
	}
	return out
}
