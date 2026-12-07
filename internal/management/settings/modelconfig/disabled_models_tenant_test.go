package modelconfig

import (
	"errors"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/usage"
)

// A business tenant inherits the system catalog and may turn off a model the
// account owner left on. It cannot turn back on a model the owner switched off,
// even with its own enabled row. The request path refuses exactly that set.
func TestDisabledModelIDsForTenantHonoursTenantOverrides(t *testing.T) {
	initModelConfigServiceTestDB(t)
	const tenant = "00000000-0000-0000-0000-0000000000aa"

	upsert := func(tenantID, modelID string, enabled bool) {
		t.Helper()
		row := usage.ModelConfigRow{ModelID: modelID, Enabled: enabled, PricingMode: "token", Source: "user"}
		if err := usage.UpsertModelConfigForTenant(tenantID, row); err != nil {
			t.Fatalf("UpsertModelConfigForTenant(%q, %q) error = %v", tenantID, modelID, err)
		}
	}
	upsert("", "sys-off", false)
	upsert("", "sys-off-tenant-on", false)
	upsert("", "sys-on-tenant-off", true)
	upsert(tenant, "Sys-Off-Tenant-On", true)
	upsert(tenant, "sys-on-tenant-off", false)
	// Writes through usage do not reach this package's cache.
	InvalidateDisabledModelCache()

	disabled := DisabledModelIDsForTenant(tenant)
	for _, want := range []string{"sys-off", "sys-on-tenant-off", "sys-off-tenant-on"} {
		if _, ok := disabled[want]; !ok {
			t.Errorf("DisabledModelIDsForTenant(tenant) missing %q (got %v)", want, disabled)
		}
	}
	listed := map[string]bool{}
	for _, row := range ListConfigsForTenant(tenant, "all") {
		listed[strings.ToLower(row.ModelID)] = row.Enabled
	}
	if listed["sys-off"] || listed["sys-off-tenant-on"] {
		t.Errorf("owner-closed models are still listed for the tenant: %v", listed)
	}
	if on, ok := listed["sys-on-tenant-off"]; !ok || on {
		t.Errorf("sys-on-tenant-off = present %v enabled %v, want listed and off so the tenant can switch it back on", ok, on)
	}

	system := DisabledModelIDsForTenant("")
	if _, ok := system["sys-off-tenant-on"]; !ok {
		t.Errorf("a tenant override leaked into the system set: sys-off-tenant-on missing (got %v)", system)
	}
	if _, ok := system["sys-on-tenant-off"]; ok {
		t.Errorf("a tenant override leaked into the system set: sys-on-tenant-off present (got %v)", system)
	}
}

func TestUpsertConfigForTenantCannotOpenOwnerClosedModel(t *testing.T) {
	initModelConfigServiceTestDB(t)
	const tenant = "00000000-0000-0000-0000-0000000000aa"
	if err := usage.UpsertModelConfigForTenant("", usage.ModelConfigRow{
		ModelID: "owner-off", Enabled: false, PricingMode: "token", Source: "user",
	}); err != nil {
		t.Fatalf("seed owner model: %v", err)
	}
	if err := usage.UpsertModelConfigForTenant("", usage.ModelConfigRow{
		ModelID: "owner-on", Enabled: true, PricingMode: "token", Source: "user",
	}); err != nil {
		t.Fatalf("seed owner-on model: %v", err)
	}

	_, err := UpsertConfigForTenant(tenant, UpsertConfigInput{ModelID: "owner-off", Enabled: true, Scope: "active"})
	if !errors.Is(err, ErrModelClosedByOwner) {
		t.Fatalf("enabling an owner-closed model: error = %v, want ErrModelClosedByOwner", err)
	}
	saved, err := UpsertConfigForTenant(tenant, UpsertConfigInput{ModelID: "owner-on", Enabled: false, Scope: "active"})
	if err != nil || saved.Enabled {
		t.Fatalf("turning off an owner-open model: saved=%+v err=%v", saved, err)
	}
	saved, err = UpsertConfigForTenant(tenant, UpsertConfigInput{ModelID: "owner-on", Enabled: true, Scope: "active"})
	if err != nil || !saved.Enabled {
		t.Fatalf("turning an owner-open model back on: saved=%+v err=%v", saved, err)
	}
}
