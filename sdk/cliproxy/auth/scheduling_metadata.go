package auth

import (
	"strconv"
	"strings"

	sdkconfig "github.com/router-for-me/CLIProxyAPI/v6/sdk/config"
)

// Selection-scoped metadata keys. The Selector interface is fixed by the SDK
// contract, so per-group scheduling settings travel with the request options
// rather than through the selector constructor. That also keeps the selectors
// themselves singletons, which is required for their cursors, sticky bindings
// and pressure counters to survive across requests.
const (
	distributionMetadataKey  = "scheduling_distribution"
	stickyMaxRequestsKey     = "sticky_max_requests"
	stickyReleaseAtLoadKey   = "sticky_release_at_load"
	stickyRebindOnKey        = "sticky_rebind_on"
	stickyRebindOnModelsKey  = "sticky_rebind_on_models"
	stickyEnabledMetadataKey = "sticky_enabled"
)

type stickyLimits struct {
	maxRequests    int
	releaseAtLoad  float64
	rebindOn       string
	rebindOnModels []string
}

func distributionFromMetadata(meta map[string]any) string {
	return sdkconfig.NormalizeDistribution(metadataStringValue(meta, distributionMetadataKey))
}

func stickyEnabledFromMetadata(meta map[string]any) bool {
	value := strings.TrimSpace(metadataStringValue(meta, stickyEnabledMetadataKey))
	if value == "" {
		return false
	}
	enabled, err := strconv.ParseBool(value)
	return err == nil && enabled
}

func stickyLimitsFromMetadata(meta map[string]any) stickyLimits {
	limits := stickyLimits{
		rebindOn: sdkconfig.NormalizeStickyRebindOn(metadataStringValue(meta, stickyRebindOnKey)),
	}
	if raw := strings.TrimSpace(metadataStringValue(meta, stickyMaxRequestsKey)); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			limits.maxRequests = parsed
		}
	}
	if raw := strings.TrimSpace(metadataStringValue(meta, stickyReleaseAtLoadKey)); raw != "" {
		if parsed, err := strconv.ParseFloat(raw, 64); err == nil && parsed > 0 {
			limits.releaseAtLoad = parsed
		}
	}
	if raw := strings.TrimSpace(metadataStringValue(meta, stickyRebindOnModelsKey)); raw != "" {
		for _, item := range strings.Split(raw, ",") {
			if trimmed := canonicalRebindModelKey(item); trimmed != "" {
				limits.rebindOnModels = append(limits.rebindOnModels, trimmed)
			}
		}
	}
	return limits
}

// effectiveRebindOn resolves the sticky failure rebind policy for model.
// Models matched by rebindOnModels always pin with "never" so high-cost prompt
// caches survive transient and failover passes unless manually released or disabled.
func (l stickyLimits) effectiveRebindOn(model string) string {
	target := canonicalRebindModelKey(model)
	if target != "" && len(l.rebindOnModels) > 0 {
		unprefixed := target
		if idx := strings.Index(unprefixed, "/"); idx > 0 && idx < len(unprefixed)-1 {
			unprefixed = unprefixed[idx+1:]
		}
		for _, pattern := range l.rebindOnModels {
			if matchRebindModelPattern(pattern, target) || (unprefixed != target && matchRebindModelPattern(pattern, unprefixed)) {
				return sdkconfig.StickyRebindOnNever
			}
		}
	}
	return sdkconfig.NormalizeStickyRebindOn(l.rebindOn)
}

func canonicalRebindModelKey(model string) string {
	model = strings.TrimSpace(model)
	if model == "" {
		return ""
	}
	parsed := parseModelSuffix(model)
	if strings.TrimSpace(parsed.ModelName) != "" {
		model = strings.TrimSpace(parsed.ModelName)
	}
	return strings.ToLower(model)
}

func matchRebindModelPattern(pattern, target string) bool {
	pattern = strings.ToLower(strings.TrimSpace(pattern))
	target = strings.ToLower(strings.TrimSpace(target))
	if pattern == "" || target == "" {
		return false
	}
	if pattern == "*" {
		return true
	}
	if !strings.Contains(pattern, "*") {
		return pattern == target
	}
	parts := strings.Split(pattern, "*")
	if parts[0] != "" && !strings.HasPrefix(target, parts[0]) {
		return false
	}
	if parts[len(parts)-1] != "" && !strings.HasSuffix(target, parts[len(parts)-1]) {
		return false
	}
	offset := len(parts[0])
	for i := 1; i < len(parts)-1; i++ {
		if parts[i] == "" {
			continue
		}
		idx := strings.Index(target[offset:], parts[i])
		if idx < 0 {
			return false
		}
		offset += idx + len(parts[i])
	}
	return true
}
