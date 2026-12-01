package antigravity

import (
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/thinking"
	"github.com/tidwall/gjson"
)

func TestApplyEmitsUppercaseThinkingLevel(t *testing.T) {
	body := []byte(`{"request":{"generationConfig":{}}}`)
	modelInfo := &registry.ModelInfo{
		ID:       "gemini-3-pro-high",
		Thinking: &registry.ThinkingSupport{Levels: []string{"low", "high"}},
	}

	got, err := NewApplier().Apply(body, thinking.ThinkingConfig{Mode: thinking.ModeLevel, Level: thinking.LevelHigh}, modelInfo)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if level := gjson.GetBytes(got, "request.generationConfig.thinkingConfig.thinkingLevel").String(); level != "HIGH" {
		t.Fatalf("thinkingLevel = %q, want HIGH: %s", level, got)
	}
}

func TestApplyModeNoneRemovesEmptyThinkingConfig(t *testing.T) {
	body := []byte(`{"request":{"generationConfig":{"thinkingConfig":{"includeThoughts":true},"temperature":0.1}}}`)
	modelInfo := &registry.ModelInfo{
		ID:       "gemini-3-pro-high",
		Thinking: &registry.ThinkingSupport{Levels: []string{"low", "high"}},
	}

	got, err := NewApplier().Apply(body, thinking.ThinkingConfig{Mode: thinking.ModeNone}, modelInfo)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if gjson.GetBytes(got, "request.generationConfig.thinkingConfig").Exists() {
		t.Fatalf("thinkingConfig must be removed: %s", got)
	}
	if gjson.GetBytes(got, "request.generationConfig.temperature").Float() != 0.1 {
		t.Fatalf("the rest of generationConfig was lost: %s", got)
	}
}

func TestApplyCapsThinkingBudgetUsingSnakeCaseMaxOutputTokens(t *testing.T) {
	body := []byte(`{"request":{"generationConfig":{"max_output_tokens":4096}}}`)
	modelInfo := &registry.ModelInfo{
		ID:                  "claude-opus-4-6-thinking",
		MaxCompletionTokens: 8192,
		Thinking:            &registry.ThinkingSupport{Min: 1024, Max: 128000},
	}

	got, err := NewApplier().Apply(body, thinking.ThinkingConfig{Mode: thinking.ModeBudget, Budget: 7000}, modelInfo)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if budget := gjson.GetBytes(got, "request.generationConfig.thinkingConfig.thinkingBudget").Int(); budget >= 4096 {
		t.Fatalf("thinkingBudget = %d, must stay under max_output_tokens 4096: %s", budget, got)
	}
}

func TestApplyDropsClaudeBudgetBelowMinimum(t *testing.T) {
	body := []byte(`{"request":{"generationConfig":{}}}`)
	modelInfo := &registry.ModelInfo{
		ID:                  "claude-opus-4-6-thinking",
		MaxCompletionTokens: 64000,
		Thinking:            &registry.ThinkingSupport{Min: 1024, Max: 128000},
	}

	got, err := NewApplier().Apply(body, thinking.ThinkingConfig{Mode: thinking.ModeBudget, Budget: 128}, modelInfo)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if gjson.GetBytes(got, "request.generationConfig.thinkingConfig").Exists() {
		t.Fatalf("a sub-minimum budget must remove thinkingConfig: %s", got)
	}
}
