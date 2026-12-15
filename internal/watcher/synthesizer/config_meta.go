package synthesizer

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
)

func (s *ConfigSynthesizer) synthesizeMetaKeys(ctx *SynthesisContext) []*coreauth.Auth {
	cfg := ctx.Config
	now := ctx.Now
	idGen := ctx.IDGenerator

	out := make([]*coreauth.Auth, 0, len(cfg.MetaKey))
	for i := range cfg.MetaKey {
		entry := cfg.MetaKey[i]
		key := strings.TrimSpace(entry.APIKey)
		if key == "" {
			continue
		}
		prefix := strings.TrimSpace(entry.Prefix)
		base := strings.TrimSpace(entry.BaseURL)
		if base == "" {
			base = config.DefaultMetaBaseURL
		}
		base = strings.TrimSuffix(base, "/")
		proxyURL := strings.TrimSpace(entry.ProxyURL)
		proxyID := strings.TrimSpace(entry.ProxyID)
		id, token := idGen.Next("meta:apikey", key, base, proxyURL)
		attrs := map[string]string{
			"source":       fmt.Sprintf("config:meta[%s]", token),
			"api_key":      key,
			"base_url":     base,
			"provider_key": "meta",
		}
		if entry.Priority != 0 {
			attrs["priority"] = strconv.Itoa(entry.Priority)
		}
		addConfigHeadersToAttrs(entry.Headers, attrs)
		label := strings.TrimSpace(entry.Name)
		if label == "" {
			label = "meta-apikey"
		}
		addProviderBindingAttrs(attrs, "", entry.ID)
		addDisableCoolingAttr(attrs, entry.DisableCooling)
		a := &coreauth.Auth{
			ID:         id,
			Provider:   "meta",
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
		ApplyConfigDisabledState(a, entry.Disabled)
		out = append(out, a)
	}
	return out
}
