package executor

import (
	"reflect"
	"testing"

	cliproxyauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	sdkmodelcatalog "github.com/router-for-me/CLIProxyAPI/v6/sdk/modelcatalog"
)

func TestBareGeminiFamilyIDAndRouting(t *testing.T) {
	family, variant, ok := BareGeminiFamilyID("gemini-4-neon-high")
	if !ok || family != "gemini-4-neon" || variant != "high" {
		t.Fatalf("BareGeminiFamilyID(gemini-4-neon-high) = (%q, %q, %v)", family, variant, ok)
	}
	family, variant, ok = BareGeminiFamilyID("gemini-3.8-flash-tiered")
	if !ok || family != "gemini-3.8-flash" || variant != "tiered" {
		t.Fatalf("BareGeminiFamilyID(gemini-3.8-flash-tiered) = (%q, %q, %v)", family, variant, ok)
	}
	if !IsBareGeminiFamilyID("gemini-4-neon") {
		t.Fatal("expected gemini-4-neon to be recognized as bare Gemini family ID")
	}
	if IsBareGeminiFamilyID("gemini-4-neon-low") {
		t.Fatal("expected gemini-4-neon-low not to be bare Gemini family ID")
	}

	prev := loadAntigravityPrimaryModels()
	t.Cleanup(func() {
		antigravityPrimaryModelsCache.mu.Lock()
		antigravityPrimaryModelsCache.models = prev
		antigravityPrimaryModelsCache.mu.Unlock()
	})

	discovered := []*sdkmodelcatalog.ModelInfo{
		{
			ID:       "gemini-4-neon-low",
			Name:     "gemini-4-neon-low",
			Thinking: &sdkmodelcatalog.ThinkingSupport{DynamicAllowed: true, Levels: []string{"low"}},
		},
		{
			ID:       "gemini-4-neon-high",
			Name:     "gemini-4-neon-high",
			Thinking: &sdkmodelcatalog.ThinkingSupport{DynamicAllowed: true, Levels: []string{"high"}},
		},
	}
	synthesized := SynthesizeAntigravityBareGeminiFamilyModels(discovered)
	if len(synthesized) != 3 {
		t.Fatalf("len(synthesized) = %d, want 3", len(synthesized))
	}
	bare := synthesized[2]
	if bare.ID != "gemini-4-neon" {
		t.Fatalf("bare.ID = %q, want gemini-4-neon", bare.ID)
	}
	if bare.Thinking == nil || !reflect.DeepEqual(bare.Thinking.Levels, []string{"low", "high"}) {
		t.Fatalf("bare.Thinking = %#v, want levels [low high]", bare.Thinking)
	}
	storeAntigravityPrimaryModels(synthesized)

	// Default resolution selects high over low.
	if got := ResolveAntigravityBareGeminiModel("gemini-4-neon", []byte(`{}`), nil); got != "gemini-4-neon-high" {
		t.Fatalf("default bare resolution = %q, want gemini-4-neon-high", got)
	}
	// Explicit thinkingLevel routes to matching suffixed variant.
	lowPayload := []byte(`{"request":{"generationConfig":{"thinkingConfig":{"thinkingLevel":"low"}}}}`)
	if got := ResolveAntigravityBareGeminiModel("gemini-4-neon", lowPayload, nil); got != "gemini-4-neon-low" {
		t.Fatalf("low bare resolution = %q, want gemini-4-neon-low", got)
	}
	// Auth-level exclusion skips excluded high variant and falls back to low.
	excludedHigh := &cliproxyauth.Auth{Attributes: map[string]string{"excluded_models": "gemini-4-neon-high"}}
	if got := ResolveAntigravityBareGeminiModel("gemini-4-neon", []byte(`{}`), excludedHigh); got != "gemini-4-neon-low" {
		t.Fatalf("excluded-high fallback = %q, want gemini-4-neon-low", got)
	}
	// Concrete non-suffixed model without variants stays untouched.
	if got := ResolveAntigravityBareGeminiModel("gemini-2.5-pro", []byte(`{}`), nil); got != "gemini-2.5-pro" {
		t.Fatalf("concrete model resolution = %q, want gemini-2.5-pro", got)
	}
}
