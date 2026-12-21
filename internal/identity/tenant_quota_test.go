package identity

import (
	"context"
	"database/sql"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
	_ "modernc.org/sqlite"
)

func TestTenantQuotaLimitsRoundTrip(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE tenants (id TEXT PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if err := ensureTenantQuotaTable(ctx, db); err != nil {
		t.Fatal(err)
	}
	limits := quota.Matrix{}
	limits.Set(quota.MetricCost, quota.PeriodMonth, 250)
	limits.Set(quota.MetricTokens, quota.PeriodDay, 500000)
	limits.Set(quota.MetricRequests, quota.PeriodWeek, 120)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeTenantQuotaLimitsTx(ctx, tx, "tenant-a", limits); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	got, err := TenantQuotaLimits(ctx, db, "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	if got.Value(quota.MetricCost, quota.PeriodMonth) != 250 ||
		got.Value(quota.MetricTokens, quota.PeriodDay) != 500000 ||
		got.Value(quota.MetricRequests, quota.PeriodWeek) != 120 {
		t.Fatalf("round-tripped limits = %+v", got)
	}
	all, err := LoadTenantQuotaLimits(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if all["tenant-a"].Value(quota.MetricCost, quota.PeriodMonth) != 250 {
		t.Fatalf("LoadTenantQuotaLimits = %+v", all)
	}

	// Replacing with the zero matrix clears every limit.
	tx, err = db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeTenantQuotaLimitsTx(ctx, tx, "tenant-a", quota.Matrix{}); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	cleared, err := TenantQuotaLimits(ctx, db, "tenant-a")
	if err != nil {
		t.Fatal(err)
	}
	if !cleared.IsZero() {
		t.Fatalf("cleared limits = %+v, want unlimited", cleared)
	}
}

func TestTenantQuotaLimitsMissingTableIsUnlimited(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	got, err := TenantQuotaLimits(ctx, db, "tenant-a")
	if err != nil {
		t.Fatalf("missing table should read as unlimited: %v", err)
	}
	if !got.IsZero() {
		t.Fatalf("missing table limits = %+v", got)
	}
}
