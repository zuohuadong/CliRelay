package executor

import (
	"path/filepath"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/thinking"
	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	sdkmodelcatalog "github.com/router-for-me/CLIProxyAPI/v6/sdk/modelcatalog"
	"github.com/tidwall/gjson"
)

var (
	defaultBareGeminiVariantSuffixes = [...]string{"high", "medium", "xhigh", "low", "max", "minimal", "tiered"}
	canonicalThinkingLevelOrder      = [...]string{"minimal", "low", "medium", "high", "xhigh", "max"}
)

// NormalizeAntigravityThinkingLevel normalizes thinking level tokens carried in
// model suffixes or Gemini generationConfig.thinkingConfig.thinkingLevel.
func NormalizeAntigravityThinkingLevel(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "minimal":
		return "minimal"
	case "low":
		return "low"
	case "medium":
		return "medium"
	case "high":
		return "high"
	case "xhigh":
		return "xhigh"
	case "max":
		return "max"
	default:
		return ""
	}
}

// DefaultBareGeminiVariantSuffixes returns the deterministic fallback order used
// to resolve a bare Gemini family ID to a concrete Antigravity model variant.
func DefaultBareGeminiVariantSuffixes() []string {
	out := make([]string, len(defaultBareGeminiVariantSuffixes))
	copy(out, defaultBareGeminiVariantSuffixes[:])
	return out
}

// CanonicalThinkingLevelOrder returns the canonical Antigravity thinking levels
// ordered from lowest to highest effort.
func CanonicalThinkingLevelOrder() []string {
	out := make([]string, len(canonicalThinkingLevelOrder))
	copy(out, canonicalThinkingLevelOrder[:])
	return out
}

// BareGeminiVariantPriority returns the preference rank of a bare Gemini variant
// suffix (lower is higher priority), or -1 if suffix is not a supported variant.
func BareGeminiVariantPriority(suffix string) int {
	norm := strings.ToLower(strings.TrimSpace(suffix))
	for i, candidate := range defaultBareGeminiVariantSuffixes {
		if norm == candidate {
			return i
		}
	}
	return -1
}

// BareGeminiFamilyID extracts the bare Gemini family ID and variant suffix from
// a suffixed Antigravity Gemini model ID (for example "gemini-4-neon-high" ->
// ("gemini-4-neon", "high", true), "gemini-3.8-flash-tiered" ->
// ("gemini-3.8-flash", "tiered", true)).
func BareGeminiFamilyID(modelID string) (family, variant string, ok bool) {
	norm := strings.ToLower(strings.TrimSpace(modelID))
	if !strings.HasPrefix(norm, "gemini-") {
		return "", "", false
	}
	sep := strings.LastIndexByte(norm, '-')
	if sep <= len("gemini-") || sep >= len(norm)-1 {
		return "", "", false
	}
	stem := norm[:sep]
	suffix := norm[sep+1:]
	if strings.HasSuffix(stem, "-tiered") {
		return "", "", false
	}
	if suffix == "tiered" || NormalizeAntigravityThinkingLevel(suffix) == suffix {
		return stem, suffix, true
	}
	return "", "", false
}

// IsBareGeminiFamilyID reports whether modelID is a candidate bare Gemini family
// ID (such as "gemini-4-neon" or "gemini-3.8-flash") rather than a suffixed
// thinking or tiered variant.
func IsBareGeminiFamilyID(modelID string) bool {
	norm := strings.ToLower(strings.TrimSpace(modelID))
	if !strings.HasPrefix(norm, "gemini-") || len(norm) <= len("gemini-") {
		return false
	}
	if sep := strings.LastIndexByte(norm, '-'); sep > len("gemini-") && sep < len(norm)-1 {
		suffix := norm[sep+1:]
		if suffix == "tiered" || NormalizeAntigravityThinkingLevel(suffix) == suffix {
			return false
		}
	}
	return true
}

// SynthesizeAntigravityBareGeminiFamilyModels publishes bare Gemini family IDs
// alongside discovered suffixed variants while preserving explicit upstream IDs.
func SynthesizeAntigravityBareGeminiFamilyModels(models []*sdkmodelcatalog.ModelInfo) []*sdkmodelcatalog.ModelInfo {
	if len(models) == 0 {
		return models
	}
	existing := make(map[string]bool, len(models))
	type familyAgg struct {
		familyID  string
		preferred *sdkmodelcatalog.ModelInfo
		bestRank  int
		levels    map[string]bool
	}
	families := make(map[string]*familyAgg)
	familyOrder := make([]string, 0, 4)

	for _, info := range models {
		if info == nil {
			continue
		}
		id := strings.ToLower(strings.TrimSpace(info.ID))
		if id == "" {
			continue
		}
		existing[id] = true
		family, variant, ok := BareGeminiFamilyID(id)
		if !ok {
			continue
		}
		rank := BareGeminiVariantPriority(variant)
		if rank < 0 {
			continue
		}
		agg, found := families[family]
		if !found {
			agg = &familyAgg{
				familyID:  family,
				preferred: info,
				bestRank:  rank,
				levels:    make(map[string]bool, 4),
			}
			families[family] = agg
			familyOrder = append(familyOrder, family)
		} else if rank < agg.bestRank {
			agg.preferred = info
			agg.bestRank = rank
		}
		if lvl := NormalizeAntigravityThinkingLevel(variant); lvl != "" {
			agg.levels[lvl] = true
		}
		if info.Thinking != nil {
			for _, l := range info.Thinking.Levels {
				if lvl := NormalizeAntigravityThinkingLevel(l); lvl != "" {
					agg.levels[lvl] = true
				}
			}
		}
	}

	if len(familyOrder) == 0 {
		return models
	}
	out := make([]*sdkmodelcatalog.ModelInfo, 0, len(models)+len(familyOrder))
	out = append(out, models...)
	for _, family := range familyOrder {
		if existing[family] {
			continue
		}
		agg := families[family]
		base := cloneAntigravityModelInfo(agg.preferred)
		if base == nil {
			continue
		}
		base.ID = family
		base.Name = family
		base.Version = family
		base.DisplayName = family
		base.Description = family
		levels := make([]string, 0, len(agg.levels))
		for _, canonical := range canonicalThinkingLevelOrder {
			if agg.levels[canonical] {
				levels = append(levels, canonical)
			}
		}
		if len(levels) > 0 {
			if base.Thinking == nil {
				base.Thinking = &sdkmodelcatalog.ThinkingSupport{DynamicAllowed: true}
			}
			base.Thinking.DynamicAllowed = true
			base.Thinking.Levels = levels
		}
		out = append(out, base)
	}
	return out
}

// ResolveAntigravityBareGeminiModel resolves a bare Gemini family ID (such as
// "gemini-4-neon" or "gemini-3.8-flash") to a concrete suffixed Antigravity
// variant based on requested thinkingLevel or deterministic priority order.
// Models that exist directly as concrete non-suffixed IDs without variants (e.g.
// "gemini-2.5-pro") pass through unchanged.
func ResolveAntigravityBareGeminiModel(modelName string, payload []byte, auth *cliproxyauth.Auth) string {
	return ResolveAntigravityBareGeminiModelWithRequest(modelName, modelName, payload, auth)
}

// ResolveAntigravityBareGeminiModelWithRequest resolves modelName while also
// checking requestedModel for an inline thinking suffix (e.g. "gemini-4-neon(low)").
func ResolveAntigravityBareGeminiModelWithRequest(modelName, requestedModel string, payload []byte, auth *cliproxyauth.Auth) string {
	parsedBase := thinking.ParseSuffix(strings.TrimSpace(modelName))
	trimmed := strings.TrimSpace(parsedBase.ModelName)
	if trimmed == "" {
		trimmed = strings.TrimSpace(modelName)
	}
	if !IsBareGeminiFamilyID(trimmed) {
		return trimmed
	}
	family := strings.ToLower(trimmed)

	available, hasExactConcrete := collectAvailableAntigravityVariantSet(family, auth)
	if hasExactConcrete && len(available) == 0 {
		return trimmed
	}
	if len(available) == 0 {
		return trimmed
	}

	requestedLevel := ""
	if parsedReq := thinking.ParseSuffix(strings.TrimSpace(requestedModel)); parsedReq.HasSuffix {
		requestedLevel = NormalizeAntigravityThinkingLevel(parsedReq.RawSuffix)
	}
	if requestedLevel == "" && parsedBase.HasSuffix {
		requestedLevel = NormalizeAntigravityThinkingLevel(parsedBase.RawSuffix)
	}
	if requestedLevel == "" {
		requestedLevel = extractRequestedAntigravityThinkingLevel(payload)
	}
	if requestedLevel != "" {
		if concrete, ok := available[requestedLevel]; ok {
			return concrete
		}
		if tiered, ok := available["tiered"]; ok {
			return tiered
		}
	}
	for _, suffix := range defaultBareGeminiVariantSuffixes {
		if concrete, ok := available[suffix]; ok {
			return concrete
		}
	}
	return trimmed
}

func collectAvailableAntigravityVariantSet(family string, auth *cliproxyauth.Auth) (map[string]string, bool) {
	variants := make(map[string]string, 4)
	hasExactConcrete := false
	addCandidate := func(id string, fromStatic bool) {
		cand := strings.TrimSpace(id)
		if cand == "" {
			return
		}
		if fromStatic && strings.EqualFold(cand, family) && !antigravityModelExcludedForAuth(cand, auth) {
			hasExactConcrete = true
		}
		candFamily, suffix, ok := BareGeminiFamilyID(cand)
		if !ok || candFamily != family {
			return
		}
		if antigravityModelExcludedForAuth(cand, auth) {
			return
		}
		if _, exists := variants[suffix]; !exists {
			variants[suffix] = strings.ToLower(cand)
		}
	}

	for _, info := range loadAntigravityPrimaryModels() {
		if info != nil {
			addCandidate(info.ID, false)
		}
	}
	for id := range registry.GetAntigravityModelConfig() {
		addCandidate(id, true)
	}
	return variants, hasExactConcrete
}

func antigravityModelExcludedForAuth(modelID string, auth *cliproxyauth.Auth) bool {
	if auth == nil || auth.Attributes == nil {
		return false
	}
	raw := strings.TrimSpace(auth.Attributes["excluded_models"])
	if raw == "" {
		return false
	}
	target := strings.ToLower(strings.TrimSpace(modelID))
	for _, pattern := range strings.Split(raw, ",") {
		pat := strings.ToLower(strings.TrimSpace(pattern))
		if pat == "" {
			continue
		}
		if pat == target {
			return true
		}
		if matched, err := filepath.Match(pat, target); err == nil && matched {
			return true
		}
	}
	return false
}

func extractRequestedAntigravityThinkingLevel(payload []byte) string {
	if len(payload) == 0 {
		return ""
	}
	for _, path := range []string{
		"request.generationConfig.thinkingConfig.thinkingLevel",
		"request.generationConfig.thinking_config.thinking_level",
		"generationConfig.thinkingConfig.thinkingLevel",
		"generationConfig.thinking_config.thinking_level",
		"generation_config.thinking_config.thinking_level",
		"reasoning_effort",
		"reasoning.effort",
	} {
		if val := gjson.GetBytes(payload, path); val.Exists() {
			if norm := NormalizeAntigravityThinkingLevel(val.String()); norm != "" {
				return norm
			}
		}
	}
	return ""
}
