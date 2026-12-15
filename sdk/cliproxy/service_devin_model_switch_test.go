package cliproxy

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	internalconfig "github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	coreauth "github.com/router-for-me/CLIProxyAPI/v6/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v6/sdk/config"
)

// Devin resells Claude, GPT and Gemini ids. The model library rows for those ids
// are created by the OpenRouter sync under the upstream vendor
// ("anthropic"/"openai"/"opencode"), not under "devin". Registration used to
// match disabled rows by owned_by, so those rows never removed the model and the
// panel's switch looked like a no-op for most of the catalog. The request path
// hides a switched-off id for every channel, so registration has to do the same.
func TestDevinRegistrationDropsDisabledCatalogModelsOwnedByVendors(t *testing.T) {
	usage.CloseDB()
	dbPath := filepath.Join(t.TempDir(), "usage.db")
	if err := usage.InitDB(dbPath, internalconfig.RequestLogStorageConfig{}, time.UTC); err != nil {
		t.Fatalf("InitDB() error = %v", err)
	}
	t.Cleanup(usage.CloseDB)

	for _, row := range []usage.ModelConfigRow{
		{ModelID: "claude-opus-5-5", OwnedBy: "anthropic", Enabled: false, Source: "openrouter"},
		{ModelID: "gpt-6-astra", OwnedBy: "openai", Enabled: false, Source: "openrouter"},
		{ModelID: "swe-2-1", OwnedBy: "devin", Enabled: true, Source: "seed"},
	} {
		if err := usage.UpsertModelConfig(row); err != nil {
			t.Fatalf("UpsertModelConfig(%s) error = %v", row.ModelID, err)
		}
	}

	service := &Service{cfg: &config.Config{}}
	auth := &coreauth.Auth{
		ID:       "devin-model-switch",
		Provider: "devin",
		Status:   coreauth.StatusActive,
		Attributes: map[string]string{
			"auth_kind": "oauth",
		},
	}
	registry := GlobalModelRegistry()
	registry.UnregisterClient(auth.ID)
	t.Cleanup(func() {
		registry.UnregisterClient(auth.ID)
	})

	service.registerModelsForAuth(context.Background(), auth)

	registered := registry.GetAvailableModelsByProvider("devin")
	for _, disabled := range []string{"claude-opus-5-5", "gpt-6-astra"} {
		if hasModelID(registered, disabled) {
			t.Fatalf("%s is switched off in the model library but still registered for devin", disabled)
		}
	}
	if !hasModelID(registered, "swe-2-1") {
		t.Fatal("an enabled devin model was dropped from registration")
	}
}
