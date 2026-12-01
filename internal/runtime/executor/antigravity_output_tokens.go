package executor

import (
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// antigravityClaudeMaxOutputTokens is the ceiling CloudCode puts on
// generationConfig.maxOutputTokens for the Claude family. Probed against the
// live upstream on 2026-09-12: 64000 answers 200 and 64001 answers a bare 400
// INVALID_ARGUMENT naming no field. The Gemini family takes 65536 at the same
// spot, which is why only Claude requests failed.
const antigravityClaudeMaxOutputTokens = 64000

// antigravityMinClaudeThinkingBudget is the smallest thinking budget Anthropic
// accepts. A smaller one is removed rather than sent to be refused.
const antigravityMinClaudeThinkingBudget = 1024

var antigravityMaxOutputTokenPaths = []string{
	"request.generationConfig.maxOutputTokens",
	"request.generationConfig.max_output_tokens",
	"request.generation_config.maxOutputTokens",
	"request.generation_config.max_output_tokens",
}

var antigravityThinkingBudgetPaths = []string{
	"request.generationConfig.thinkingConfig.thinkingBudget",
	"request.generationConfig.thinkingConfig.thinking_budget",
	"request.generationConfig.thinking_config.thinkingBudget",
	"request.generationConfig.thinking_config.thinking_budget",
}

// antigravityOutputTokenCap returns the model's upstream completion ceiling,
// preferring the static Antigravity model table and falling back to the Claude
// family limit.
func antigravityOutputTokenCap(modelName string) int {
	lower := strings.ToLower(strings.TrimSpace(modelName))
	if cfg := registry.GetAntigravityModelConfig()[lower]; cfg != nil && cfg.MaxCompletionTokens > 0 {
		return cfg.MaxCompletionTokens
	}
	if strings.Contains(lower, "claude") {
		return antigravityClaudeMaxOutputTokens
	}
	return 0
}

// clampAntigravityOutputTokens caps maxOutputTokens at what the model accepts,
// preserving a smaller caller limit, and keeps a Claude thinking budget under
// the cap it lands on.
//
// Clients pick their own ceiling and agent clients ask for the largest one they
// know of — 65536 is common — so the value went upstream unchanged and failed
// every Claude request before a single token was generated. The failure names
// no field, so it reads as "the model is broken" rather than as one number
// being one too high.
func clampAntigravityOutputTokens(payload string, modelName string) string {
	payload = string(canonicalizeAntigravityGenerationConfig([]byte(payload)))

	cap := antigravityOutputTokenCap(modelName)
	callerMax := int64(0)
	for _, path := range antigravityMaxOutputTokenPaths {
		value := gjson.Get(payload, path)
		if !value.Exists() {
			continue
		}
		if value.Int() > 0 && (callerMax == 0 || value.Int() < callerMax) {
			callerMax = value.Int()
		}
	}
	if callerMax == 0 {
		// No caller ceiling: leave the upstream default alone. A thinking
		// budget without maxOutputTokens is valid on its own.
		return payload
	}

	effective := callerMax
	if cap > 0 && effective > int64(cap) {
		effective = int64(cap)
	}
	updated, err := sjson.Set(payload, "request.generationConfig.maxOutputTokens", effective)
	if err != nil {
		return payload
	}
	for _, path := range antigravityMaxOutputTokenPaths[1:] {
		updated, _ = sjson.Delete(updated, path)
	}
	if gen := gjson.Get(updated, "request.generation_config"); gen.IsObject() && len(gen.Map()) == 0 {
		updated, _ = sjson.Delete(updated, "request.generation_config")
	}

	if !strings.Contains(strings.ToLower(modelName), "claude") {
		return updated
	}
	for _, path := range antigravityThinkingBudgetPaths {
		budget := gjson.Get(updated, path)
		if !budget.Exists() {
			continue
		}
		value := budget.Int()
		if value < 0 {
			continue
		}
		if value < antigravityMinClaudeThinkingBudget {
			updated, _ = sjson.Delete(updated, "request.generationConfig.thinkingConfig")
			updated, _ = sjson.Delete(updated, "request.generationConfig.thinking_config")
			return updated
		}
		if value >= effective {
			updated, _ = sjson.Set(updated, path, effective-1)
		}
	}
	return updated
}
