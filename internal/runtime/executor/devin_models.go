package executor

import (
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
)

// devinEffortSuffixes are the model-name suffixes the upstream itself uses to
// select a thinking level, so a client that already asks for "swe-2-high" is
// passed through instead of being re-mapped.
var devinEffortSuffixes = []string{
	"-none", "-minimal", "-low", "-medium", "-high", "-xhigh", "-max",
	"-fast", "-slow", "-priority", "-lightning", "-thinking",
	"_none", "_minimal", "_low", "_medium", "_high", "_xhigh", "_max", "_thinking",
}

// devinPrivateAliases are upstream ids that cannot be derived from a model name.
var devinPrivateAliases = map[string]string{
	"claude-haiku-4-5": "MODEL_PRIVATE_11",
	"gpt-4-1":          "MODEL_CHAT_GPT_4_1_2025_04_14",
}

func hasDevinEffortSuffix(model string) bool {
	lower := strings.ToLower(strings.TrimSpace(model))
	for _, suffix := range devinEffortSuffixes {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}

// normalizeDevinEffort maps every spelling of a thinking level onto the token the
// upstream model id uses. An empty result means "no level was asked for".
func normalizeDevinEffort(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "minimal", "low", "medium", "high", "xhigh", "max", "none":
		return strings.ToLower(strings.TrimSpace(raw))
	case "thinking", "auto", "default":
		return "medium"
	case "0":
		return "none"
	default:
		return ""
	}
}

// clampDevinEffort keeps a requested level inside what the model advertises,
// falling back to the given default when nothing was requested.
func clampDevinEffort(requested string, levels []string, fallback string) string {
	if len(levels) == 0 {
		if requested != "" {
			return requested
		}
		return fallback
	}
	if requested == "" {
		return fallback
	}
	for _, level := range levels {
		if strings.EqualFold(level, requested) {
			return strings.ToLower(level)
		}
	}
	return fallback
}

// devinModelUID resolves a requested model into the upstream chat model id the
// wire carries in field 21.
//
// The upstream accepts either a bare catalog id plus an effort suffix
// ("swe-2-high"), or one of its private ids. Requesting a level the model does
// not have is clamped rather than forwarded, because the upstream answers an
// unknown level with a bare 400 that names no field.
func devinModelUID(model, level, budgetLevel string) string {
	clean := strings.TrimSpace(model)
	if clean == "" {
		return "swe-2-high"
	}
	if strings.HasPrefix(strings.ToLower(clean), "devin/") {
		clean = clean[len("devin/"):]
	}
	if hasDevinEffortSuffix(clean) {
		return clean
	}

	base := clean
	requested := strings.TrimSpace(level)
	if idx := strings.LastIndex(clean, ":"); idx > 0 {
		base = strings.TrimSpace(clean[:idx])
		requested = strings.TrimSpace(clean[idx+1:])
	}
	effort := normalizeDevinEffort(requested)
	if effort == "" {
		effort = normalizeDevinEffort(budgetLevel)
	}

	lower := strings.ToLower(base)
	canonical := strings.ReplaceAll(lower, ".", "-")
	if alias, ok := devinPrivateAliases[canonical]; ok {
		return alias
	}
	if canonical == "claude-sonnet-4-5" || strings.Contains(canonical, "sonnet-4-5") {
		if effort != "" && effort != "none" {
			return "MODEL_PRIVATE_3"
		}
		return "MODEL_PRIVATE_2"
	}
	if canonical == "gemini-3-flash" {
		canonical = "gemini-3-8-flash"
	}

	catalog := registry.GetDevinModelConfig()
	info := catalog[canonical]
	if info == nil {
		info = catalog[lower]
	}
	var levels []string
	if info != nil {
		levels = info.ThinkingLevels
	}

	switch canonical {
	case "swe-1-7":
		if clampDevinEffort(effort, levels, "medium") == "medium" {
			return "swe-1-7-medium"
		}
		return "swe-1-7"
	case "swe-1-6":
		if effort == "fast" {
			return "swe-1-6-fast"
		}
		return "swe-1-6"
	}

	resolved := clampDevinEffort(effort, levels, defaultDevinEffort(levels))
	if resolved == "" || resolved == "none" {
		if len(levels) == 0 {
			return canonical
		}
		return canonical + "-none"
	}
	if len(levels) == 0 {
		// Nothing in the catalog: the bare id is the safest shape, and the
		// suffixed one when the caller named a level.
		if effort == "" {
			return canonical
		}
		return canonical + "-" + resolved
	}
	return canonical + "-" + resolved
}

// defaultDevinEffort picks the level used when a request names none: medium when
// the model has it, otherwise its lowest advertised level.
func defaultDevinEffort(levels []string) string {
	for _, level := range levels {
		if strings.EqualFold(level, "medium") {
			return "medium"
		}
	}
	if len(levels) > 0 {
		return strings.ToLower(levels[0])
	}
	return ""
}
