package serviceapp

import (
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/runtime/executor"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/config"
	sdkmodelcatalog "github.com/router-for-me/CLIProxyAPI/v6/sdk/modelcatalog"
)

func resolveSub2APIConfigModels(
	cfg *config.Config,
	auth *coreauth.Auth,
	provider string,
	staticModels []*sdkmodelcatalog.ModelInfo,
) (models []*sdkmodelcatalog.ModelInfo, excluded []string, ownedBy string, ok bool) {
	models = staticModels
	switch provider {
	case "zhipu":
		ownedBy = "zhipu"
		entry := resolveConfigZhipuKey(cfg, auth)
		if entry == nil || entry.Disabled {
			return nil, nil, "", false
		}
		if len(entry.Models) > 0 {
			models = buildNamedConfigModels(entry.Models, staticModels, ownedBy, provider)
		}
		return models, entry.ExcludedModels, ownedBy, true
	case "deepseek":
		ownedBy = "deepseek"
		entry := resolveConfigDeepSeekKey(cfg, auth)
		if entry == nil || entry.Disabled {
			return nil, nil, "", false
		}
		if len(entry.Models) > 0 {
			models = buildNamedConfigModels(entry.Models, staticModels, ownedBy, provider)
		}
		return models, entry.ExcludedModels, ownedBy, true
	case "minimax":
		ownedBy = "minimax"
		entry := resolveConfigMiniMaxKey(cfg, auth)
		if entry == nil {
			// Legacy OpenAICompatibility "MiniMax" entries synthesize provider="minimax"
			// with compat_name="MiniMax"; let those keep their static/compat registration.
			if auth != nil && strings.TrimSpace(auth.Attributes["compat_name"]) != "" {
				return staticModels, nil, ownedBy, true
			}
			return nil, nil, "", false
		}
		if entry.Disabled {
			return nil, nil, "", false
		}
		if len(entry.Models) > 0 {
			models = buildNamedConfigModels(entry.Models, staticModels, ownedBy, provider)
		}
		return models, entry.ExcludedModels, ownedBy, true
	case "typesafe":
		ownedBy = "typesafe"
		entry := resolveConfigTypeSafeKey(cfg, auth)
		if entry == nil || entry.Disabled {
			return nil, nil, "", false
		}
		if len(entry.Models) > 0 {
			// TypeSafe always exposes jev-latest unless explicitly aliased/listed; keep
			// single bare upstream mapping reachable under jev-latest as well.
			models = buildNamedConfigModels(entry.Models, staticModels, ownedBy, provider)
			if len(entry.Models) == 1 && strings.TrimSpace(entry.Models[0].Alias) == "" {
				models = append(append([]*sdkmodelcatalog.ModelInfo(nil), staticModels...), models...)
			}
		}
		return models, entry.ExcludedModels, ownedBy, true
	default:
		return nil, nil, "", false
	}
}

func resolveConfigZhipuKey(cfg *config.Config, auth *coreauth.Auth) *config.ZhipuKey {
	if cfg == nil || auth == nil || auth.Attributes == nil {
		return nil
	}
	attrID := strings.TrimSpace(auth.Attributes["provider_key_id"])
	attrKey := strings.TrimSpace(auth.Attributes["api_key"])
	for i := range cfg.ZhipuKey {
		e := &cfg.ZhipuKey[i]
		if (attrID != "" && e.ID == attrID) || (attrKey != "" && strings.EqualFold(strings.TrimSpace(e.APIKey), attrKey)) {
			return e
		}
	}
	return nil
}

func resolveConfigDeepSeekKey(cfg *config.Config, auth *coreauth.Auth) *config.DeepSeekKey {
	if cfg == nil || auth == nil || auth.Attributes == nil {
		return nil
	}
	attrID := strings.TrimSpace(auth.Attributes["provider_key_id"])
	attrKey := strings.TrimSpace(auth.Attributes["api_key"])
	for i := range cfg.DeepSeekKey {
		e := &cfg.DeepSeekKey[i]
		if (attrID != "" && e.ID == attrID) || (attrKey != "" && strings.EqualFold(strings.TrimSpace(e.APIKey), attrKey)) {
			return e
		}
	}
	return nil
}

func resolveConfigMiniMaxKey(cfg *config.Config, auth *coreauth.Auth) *config.MiniMaxKey {
	if cfg == nil || auth == nil || auth.Attributes == nil {
		return nil
	}
	attrID := strings.TrimSpace(auth.Attributes["provider_key_id"])
	attrKey := strings.TrimSpace(auth.Attributes["api_key"])
	for i := range cfg.MiniMaxKey {
		e := &cfg.MiniMaxKey[i]
		if (attrID != "" && e.ID == attrID) || (attrKey != "" && strings.EqualFold(strings.TrimSpace(e.APIKey), attrKey)) {
			return e
		}
	}
	return nil
}

func resolveConfigTypeSafeKey(cfg *config.Config, auth *coreauth.Auth) *config.TypeSafeKey {
	if cfg == nil || auth == nil || auth.Attributes == nil {
		return nil
	}
	attrID := strings.TrimSpace(auth.Attributes["provider_key_id"])
	attrKey := strings.TrimSpace(auth.Attributes["api_key"])
	for i := range cfg.TypeSafeKey {
		e := &cfg.TypeSafeKey[i]
		if (attrID != "" && e.ID == attrID) || (attrKey != "" && strings.EqualFold(strings.TrimSpace(e.APIKey), attrKey)) {
			return e
		}
	}
	return nil
}

func newSub2APIExecutor(provider string, cfg *config.Config) (coreauth.ProviderExecutor, bool) {
	switch provider {
	case "zhipu":
		return executor.NewZhipuExecutor(cfg), true
	case "deepseek":
		return executor.NewDeepSeekExecutor(cfg), true
	case "typesafe":
		return executor.NewTypeSafeExecutor(cfg), true
	default:
		return nil, false
	}
}
