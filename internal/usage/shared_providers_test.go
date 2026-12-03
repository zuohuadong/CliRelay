package usage

import (
	"context"
	"slices"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/storage/sqlstore/resourcegrants"
)

func TestListProviderResourcesSkipsEntriesWithoutStableID(t *testing.T) {
	cfg := &config.Config{
		GeminiKey: []config.GeminiKey{
			{ID: "a0000000-0000-4000-8000-000000000001", Name: "One"},
			{APIKey: "legacy-without-id"},
		},
		VertexCompatAPIKey: []config.VertexCompatKey{{ID: "d0000000-0000-4000-8000-000000000001", Prefix: "team"}},
	}
	got := ListProviderResources(cfg)
	want := []ProviderResource{
		{Kind: ProviderKindGemini, ID: "a0000000-0000-4000-8000-000000000001", Name: "One"},
		{Kind: ProviderKindVertex, ID: "d0000000-0000-4000-8000-000000000001", Name: "team"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("ListProviderResources = %+v, want %+v", got, want)
	}
	if kind, id, ok := ParseProviderResourceID("gemini:a0000000-0000-4000-8000-000000000001"); !ok ||
		kind != ProviderKindGemini || id != "a0000000-0000-4000-8000-000000000001" {
		t.Fatalf("ParseProviderResourceID = %q, %q, %v", kind, id, ok)
	}
	for _, bad := range []string{"a0000000-0000-4000-8000-000000000001", "unknown:x", "gemini:", "gemini:a:b"} {
		if _, _, ok := ParseProviderResourceID(bad); ok {
			t.Fatalf("ParseProviderResourceID accepted %q", bad)
		}
	}
}

func TestBuildTenantRuntimeConfigMergesGrantedProviders(t *testing.T) {
	cleanup := setupProxyPoolTestDB(t)
	defer cleanup()
	initRuntimeSettingsTable(getDB())

	const tenantA = "11111111-1111-1111-1111-111111111111"
	const tenantB = "22222222-2222-2222-2222-222222222222"
	// Provider entries are stored with UUID IDs; anything else is replaced on
	// save, so a grant could never point at it.
	const (
		idShared  = "a0000000-0000-4000-8000-000000000001"
		idPrivate = "a0000000-0000-4000-8000-000000000003"
		idAll     = "a0000000-0000-4000-8000-000000000004"
		idOwn     = "a0000000-0000-4000-8000-000000000002"
		idClaude  = "b0000000-0000-4000-8000-000000000001"
		idCompat  = "c0000000-0000-4000-8000-000000000001"
		idCompatK = "c0000000-0000-4000-8000-000000000002"
		idVertex  = "d0000000-0000-4000-8000-000000000001"
	)
	ctx := context.Background()

	// The platform's entries live in the live config, where the stored system
	// settings are applied at boot.
	system := &config.Config{}
	system.GeminiKey = []config.GeminiKey{
		{ID: idShared, APIKey: "gemini-platform-key", Name: "Platform Gemini"},
		{ID: idPrivate, APIKey: "gemini-private-key", Name: "Private"},
		{ID: idAll, APIKey: "gemini-all-key", Name: "Everybody"},
	}
	system.ClaudeKey = []config.ClaudeKey{{ID: idClaude, APIKey: "claude-platform-key"}}
	system.OpenAICompatibility = []config.OpenAICompatibility{{
		ID:      idCompat,
		Name:    "Compat",
		BaseURL: "https://compat.example/v1",
		APIKeyEntries: []config.OpenAICompatibilityAPIKey{
			{ID: idCompatK, APIKey: "compat-platform-key", ProxyURL: "http://proxy.internal:8080"},
		},
	}}
	system.VertexCompatAPIKey = []config.VertexCompatKey{{ID: idVertex, APIKey: "vertex-platform-key", Prefix: "team"}}
	// No stable ID: it cannot be listed, so it cannot be granted.
	system.CodexKey = []config.CodexKey{{APIKey: "codex-without-id"}}

	// Tenant A owns a Gemini entry under the ID of a shared one: it wins.
	if err := UpsertRuntimeSettingForTenant(tenantA, RuntimeSettingGeminiKeys, []config.GeminiKey{
		{ID: idShared, APIKey: "gemini-tenant-key", Name: "A's Gemini"},
		{ID: idOwn, APIKey: "gemini-own-key", Name: "A's own"},
	}); err != nil {
		t.Fatal(err)
	}
	for _, grant := range []struct {
		kind, id string
		tenants  []string
	}{
		{ProviderKindGemini, idShared, []string{tenantA, tenantB}},
		{ProviderKindGemini, idAll, []string{resourcegrants.AllTenants}},
		{ProviderKindClaude, idClaude, []string{tenantB}},
		{ProviderKindOpenAICompat, idCompat, []string{tenantA}},
		{ProviderKindVertex, idVertex, []string{tenantA}},
	} {
		if _, err := ReplaceResourceGrants(ctx, resourcegrants.KindProvider, []string{ProviderResourceID(grant.kind, grant.id)}, grant.tenants); err != nil {
			t.Fatal(err)
		}
	}
	if !HasSharedProviders() {
		t.Fatal("HasSharedProviders = false after granting providers")
	}

	a := BuildTenantRuntimeConfig(system, tenantA)
	got := geminiKeysByID(a.GeminiKey)
	if !slices.Equal(got[idShared], []string{"gemini-tenant-key", "A's Gemini"}) ||
		!slices.Equal(got[idOwn], []string{"gemini-own-key", "A's own"}) ||
		!slices.Equal(got[idAll], []string{"gemini-all-key", "Everybody"}) || len(a.GeminiKey) != 3 {
		t.Fatalf("tenant A gemini = %+v, want its two own entries then the shared %s", a.GeminiKey, idAll)
	}
	if a.GeminiKey[0].ID != idShared || a.GeminiKey[1].ID != idOwn || a.GeminiKey[2].ID != idAll {
		t.Fatalf("tenant A gemini order = %+v, want own entries first", a.GeminiKey)
	}
	if got[idPrivate] != nil {
		t.Fatalf("tenant A was handed an unshared platform entry: %+v", a.GeminiKey)
	}
	if len(a.ClaudeKey) != 0 || len(a.CodexKey) != 0 {
		t.Fatalf("tenant A got providers it was not granted: claude=%+v codex=%+v", a.ClaudeKey, a.CodexKey)
	}
	if len(a.OpenAICompatibility) != 1 || a.OpenAICompatibility[0].APIKeyEntries[0].APIKey != "compat-platform-key" {
		t.Fatalf("tenant A openai-compatibility = %+v", a.OpenAICompatibility)
	}
	if len(a.VertexCompatAPIKey) != 1 || a.VertexCompatAPIKey[0].APIKey != "vertex-platform-key" {
		t.Fatalf("tenant A vertex = %+v", a.VertexCompatAPIKey)
	}

	b := BuildTenantRuntimeConfig(system, tenantB)
	if got := geminiKeysByID(b.GeminiKey); !slices.Equal(got[idShared], []string{"gemini-platform-key", "Platform Gemini"}) ||
		!slices.Equal(got[idAll], []string{"gemini-all-key", "Everybody"}) || len(b.GeminiKey) != 2 {
		t.Fatalf("tenant B gemini = %+v, want the shared %s and %s", b.GeminiKey, idShared, idAll)
	}
	if len(b.ClaudeKey) != 1 || len(b.OpenAICompatibility) != 0 || len(b.VertexCompatAPIKey) != 0 {
		t.Fatalf("tenant B providers = claude %+v compat %+v vertex %+v", b.ClaudeKey, b.OpenAICompatibility, b.VertexCompatAPIKey)
	}

	// The snapshot is a copy: a later rotation of the platform key does not
	// change what the tenant was built with.
	system.GeminiKey[2].APIKey = "rotated"
	if a.GeminiKey[2].APIKey != "gemini-all-key" {
		t.Fatalf("tenant A's snapshot followed a live edit: %+v", a.GeminiKey[2])
	}

	// The system tenant owns everything and is never merged into.
	if own := BuildTenantRuntimeConfig(system, systemTenantID); len(own.GeminiKey) != 3 || len(own.ClaudeKey) != 1 {
		t.Fatalf("system tenant gemini = %+v", own.GeminiKey)
	}
	if shared := SharedProvidersForTenant(system, systemTenantID); len(shared.Gemini) != 0 || len(shared.Claude) != 0 {
		t.Fatalf("the system tenant was handed its own entries: %+v", shared)
	}

	// A management edit starts from the tenant's rows only: a save must never
	// persist a shared key as the tenant's own.
	fresh := FreshRuntimeConfig(system, tenantA)
	if got := geminiKeysByID(fresh.GeminiKey); len(fresh.GeminiKey) != 2 || got[idAll] != nil ||
		!slices.Equal(got[idShared], []string{"gemini-tenant-key", "A's Gemini"}) {
		t.Fatalf("FreshRuntimeConfig gemini = %+v, want only tenant A's own entries", fresh.GeminiKey)
	}
	if len(fresh.OpenAICompatibility) != 0 || len(fresh.VertexCompatAPIKey) != 0 {
		t.Fatalf("FreshRuntimeConfig carries shared entries: compat %+v vertex %+v", fresh.OpenAICompatibility, fresh.VertexCompatAPIKey)
	}

	// Revoking the last grant turns the flag off and empties the grantees.
	for _, resource := range ListProviderResources(system) {
		if _, err := ReplaceResourceGrants(ctx, resourcegrants.KindProvider, []string{ProviderResourceID(resource.Kind, resource.ID)}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if HasSharedProviders() {
		t.Fatal("HasSharedProviders = true after every grant was revoked")
	}
	if after := BuildTenantRuntimeConfig(system, tenantB); len(after.GeminiKey) != 0 || len(after.ClaudeKey) != 0 {
		t.Fatalf("tenant B still runs shared providers after revocation: %+v %+v", after.GeminiKey, after.ClaudeKey)
	}
}

func geminiKeysByID(entries []config.GeminiKey) map[string][]string {
	out := make(map[string][]string, len(entries))
	for _, entry := range entries {
		out[entry.ID] = []string{entry.APIKey, entry.Name}
	}
	return out
}
