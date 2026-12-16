package authfiles

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
	_ "modernc.org/sqlite"
)

func TestAppendDisabledModelEntriesKeepsCatalogModels(t *testing.T) {
	usage.CloseDB()
	dbPath := filepath.Join(t.TempDir(), "usage.db")
	if err := usage.InitDB(dbPath, config.RequestLogStorageConfig{}, time.UTC); err != nil {
		t.Fatalf("InitDB() error = %v", err)
	}
	t.Cleanup(usage.CloseDB)

	for _, row := range []usage.ModelConfigRow{
		// Devin resells this id; the OpenRouter sync row is owned by anthropic.
		{ModelID: "claude-opus-5-5", OwnedBy: "anthropic", Enabled: false, Source: "openrouter"},
		{ModelID: "swe-2-1", OwnedBy: "devin", Enabled: true, Source: "seed"},
		{ModelID: "unrelated-model", OwnedBy: "acme", Enabled: false, Source: "user"},
	} {
		if err := usage.UpsertModelConfig(row); err != nil {
			t.Fatalf("UpsertModelConfig(%s) error = %v", row.ModelID, err)
		}
	}

	entries := AppendDisabledModelEntries("", "devin", []map[string]any{{"id": "swe-2-1"}})

	seen := make(map[string]bool, len(entries))
	for _, entry := range entries {
		id, _ := entry["id"].(string)
		if seen[id] {
			t.Fatalf("duplicate entry for %q", id)
		}
		seen[id] = true
		if id == "claude-opus-5-5" {
			if entry["enabled"] != false {
				t.Fatalf("disabled entry enabled = %#v, want false", entry["enabled"])
			}
			if entry["owned_by"] != "devin" {
				t.Fatalf("disabled entry owned_by = %#v, want the provider's owner devin", entry["owned_by"])
			}
		}
	}
	if !seen["claude-opus-5-5"] {
		t.Fatalf("disabled devin catalog model missing from auth-file models: %v", entries)
	}
	if !seen["swe-2-1"] {
		t.Fatal("registered model was dropped")
	}
	if seen["unrelated-model"] {
		t.Fatal("disabled model from another provider leaked into devin")
	}
}

func TestAppendExcludedModelEntriesKeepsExcludedDevinModels(t *testing.T) {
	entries := AppendExcludedModelEntries("", "devin", []string{"gpt-6-sol"}, []map[string]any{
		{"id": "swe-2-1", "owned_by": "devin"},
	})
	found := false
	for _, entry := range entries {
		if entry["id"] == "gpt-6-sol" {
			found = true
			if entry["enabled"] != false || entry["excluded"] != true || entry["owned_by"] != "devin" {
				t.Fatalf("excluded entry = %#v", entry)
			}
		}
	}
	if !found {
		t.Fatalf("gpt-6-sol missing from entries: %#v", entries)
	}
}
