package api

import (
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/modeldiscovery"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/registry"
	sdkmodelcatalog "github.com/router-for-me/CLIProxyAPI/v6/sdk/modelcatalog"
)

// A Codex plan answers model_not_in_accessible_catalog for ids its live list
// does not contain, so those ids must not be advertised. Other providers' ids
// and a tenant with no stored list are untouched.
func TestFilterModelsNotInAccountCatalog(t *testing.T) {
	const tenant = "tenant-catalog-filter"
	reg := registry.GetGlobalRegistry()
	clientID := "codex-catalog-filter-client"
	reg.RegisterClient(clientID, "codex", []*registry.ModelInfo{
		{ID: "gpt-6.2-sol", Object: "model", OwnedBy: "openai"},
		{ID: "gpt-5.1-codex", Object: "model", OwnedBy: "openai"},
	})
	otherID := "claude-catalog-filter-client"
	reg.RegisterClient(otherID, "claude", []*registry.ModelInfo{
		{ID: "claude-sonnet-4-5", Object: "model", OwnedBy: "anthropic"},
	})
	t.Cleanup(func() {
		reg.UnregisterClient(clientID)
		reg.UnregisterClient(otherID)
		modeldiscovery.Store(tenant, "codex", nil)
	})

	models := []map[string]interface{}{
		{"id": "gpt-6.2-sol"},
		{"id": "gpt-5.1-codex"},
		{"id": "claude-sonnet-4-5"},
	}

	// No stored list yet: nothing is dropped.
	if got := filterModelsNotInAccountCatalog(tenant, models); len(got) != 3 {
		t.Fatalf("without a stored list got %d models, want 3: %v", len(got), got)
	}

	modeldiscovery.Store(tenant, "codex", []*sdkmodelcatalog.ModelInfo{{ID: "gpt-6.2-sol"}})
	got := filterModelsNotInAccountCatalog(tenant, models)
	if len(got) != 2 {
		t.Fatalf("got %d models, want 2: %v", len(got), got)
	}
	kept := map[string]bool{}
	for _, model := range got {
		kept[model["id"].(string)] = true
	}
	if kept["gpt-5.1-codex"] {
		t.Fatal("gpt-5.1-codex is not in the account list but was kept")
	}
	if !kept["gpt-6.2-sol"] || !kept["claude-sonnet-4-5"] {
		t.Fatalf("kept = %v, want gpt-6.2-sol and the other provider's model", kept)
	}
}
