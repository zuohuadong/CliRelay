package api

import "testing"

func TestEnrichOpenAIModelsClampsContextWindowToStaticLimit(t *testing.T) {
	models := []map[string]interface{}{
		{
			"id":                 "swe-2-1",
			"context_window":     float64(272000),
			"max_context_window": float64(272000),
		},
		{
			"id":                 "swe-2-1",
			"context_window":     float64(200000),
			"max_context_window": float64(200000),
		},
	}

	enrichOpenAIModelsWithStaticCapabilities(models)

	if got := models[0]["context_window"]; got != 262144 {
		t.Fatalf("context_window = %#v, want 262144", got)
	}
	if got := models[0]["max_context_window"]; got != 262144 {
		t.Fatalf("max_context_window = %#v, want 262144", got)
	}
	if got := models[1]["context_window"]; got != float64(200000) {
		t.Fatalf("smaller provider window = %#v, want 200000", got)
	}
}
