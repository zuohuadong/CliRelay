package cliproxy

import (
	"strings"
	"time"

	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/config"
	sdkmodelcatalog "github.com/router-for-me/CLIProxyAPI/v6/sdk/modelcatalog"
)

func (s *Service) resolveSub2APIServiceModels(a *coreauth.Auth, provider, authKind string, excluded []string) ([]*ModelInfo, []string, bool) {
	staticModels := sdkmodelcatalog.StaticModelDefinitionsByChannel(provider)
	if s == nil || s.cfg == nil || a == nil {
		return staticModels, excluded, true
	}
	attrID := ""
	attrKey := ""
	if a.Attributes != nil {
		attrID = strings.TrimSpace(a.Attributes["provider_key_id"])
		attrKey = strings.TrimSpace(a.Attributes["api_key"])
	}
	match := func(id, key string) bool {
		return (attrID != "" && id == attrID) || (attrKey != "" && strings.EqualFold(strings.TrimSpace(key), attrKey))
	}

	switch provider {
	case "zhipu":
		for i := range s.cfg.ZhipuKey {
			e := &s.cfg.ZhipuKey[i]
			if match(e.ID, e.APIKey) {
				if e.Disabled {
					return nil, nil, true
				}
				models := staticModels
				if len(e.Models) > 0 {
					models = buildSub2APIServiceConfigModels(e.Models, staticModels, "zhipu", "zhipu")
				}
				if authKind == "apikey" && len(e.ExcludedModels) > 0 {
					excluded = e.ExcludedModels
				}
				return models, excluded, true
			}
		}
	case "deepseek":
		for i := range s.cfg.DeepSeekKey {
			e := &s.cfg.DeepSeekKey[i]
			if match(e.ID, e.APIKey) {
				if e.Disabled {
					return nil, nil, true
				}
				models := staticModels
				if len(e.Models) > 0 {
					models = buildSub2APIServiceConfigModels(e.Models, staticModels, "deepseek", "deepseek")
				}
				if authKind == "apikey" && len(e.ExcludedModels) > 0 {
					excluded = e.ExcludedModels
				}
				return models, excluded, true
			}
		}
	case "minimax":
		for i := range s.cfg.MiniMaxKey {
			e := &s.cfg.MiniMaxKey[i]
			if match(e.ID, e.APIKey) {
				if e.Disabled {
					return nil, nil, true
				}
				models := staticModels
				if len(e.Models) > 0 {
					models = buildSub2APIServiceConfigModels(e.Models, staticModels, "minimax", "minimax")
				}
				if authKind == "apikey" && len(e.ExcludedModels) > 0 {
					excluded = e.ExcludedModels
				}
				return models, excluded, true
			}
		}
		if a.Attributes != nil && strings.TrimSpace(a.Attributes["compat_name"]) != "" {
			return nil, excluded, false
		}
	case "typesafe":
		for i := range s.cfg.TypeSafeKey {
			e := &s.cfg.TypeSafeKey[i]
			if match(e.ID, e.APIKey) {
				if e.Disabled {
					return nil, nil, true
				}
				models := staticModels
				if len(e.Models) > 0 {
					models = buildSub2APIServiceConfigModels(e.Models, staticModels, "typesafe", "typesafe")
					if len(e.Models) == 1 && strings.TrimSpace(e.Models[0].Alias) == "" {
						models = append(append([]*ModelInfo(nil), staticModels...), models...)
					}
				}
				if authKind == "apikey" && len(e.ExcludedModels) > 0 {
					excluded = e.ExcludedModels
				}
				return models, excluded, true
			}
		}
	default:
		return nil, excluded, false
	}
	return staticModels, excluded, true
}

func buildSub2APIServiceConfigModels(entries []config.Sub2APIModel, staticModels []*ModelInfo, ownedBy, modelType string) []*ModelInfo {
	staticByID := make(map[string]*ModelInfo, len(staticModels))
	for _, m := range staticModels {
		if m != nil && strings.TrimSpace(m.ID) != "" {
			staticByID[strings.ToLower(strings.TrimSpace(m.ID))] = m
		}
	}
	now := time.Now().Unix()
	seen := make(map[string]struct{}, len(entries))
	out := make([]*ModelInfo, 0, len(entries))
	for _, entry := range entries {
		name := strings.TrimSpace(entry.Name)
		alias := strings.TrimSpace(entry.Alias)
		if name == "" {
			continue
		}
		id := name
		if alias != "" {
			id = alias
		}
		key := strings.ToLower(id)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		if base, ok := staticByID[strings.ToLower(name)]; ok && base != nil {
			cp := *base
			cp.ID = id
			cp.Name = name
			out = append(out, &cp)
			continue
		}
		out = append(out, &ModelInfo{
			ID:          id,
			Name:        name,
			Object:      "model",
			Created:     now,
			OwnedBy:     ownedBy,
			Type:        modelType,
			DisplayName: id,
		})
	}
	return out
}
