package usage

import (
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
)

func seedTenantSnapshotRow(t *testing.T, tenantID, keyID, kind, start, model string, cost float64, requests, tokens int64, now time.Time) {
	t.Helper()
	if _, err := getDB().Exec(`INSERT INTO usage_rollup_buckets
		(tenant_id,bucket_kind,bucket_start,api_key_id,end_user_id,model,cost_total,request_count,total_tokens,updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?)`,
		tenantID, kind, start, keyID, "user-"+keyID, model, cost, requests, tokens, now); err != nil {
		t.Fatalf("insert tenant rollup row: %v", err)
	}
}

func TestTenantQuotaUsageAggregatesAllSubjectsOfTenant(t *testing.T) {
	initTestUsageDB(t, config.RequestLogStorageConfig{})
	now := time.Date(2026, 7, 22, 12, 30, 45, 0, time.UTC)
	const tenantA = "tenant-a"
	const tenantB = "tenant-b"

	seedTenantSnapshotRow(t, tenantA, "key-a1", rollupBucketDay, "2026-07-22", "claude-opus-4-5", 5, 1, 100, now)
	seedTenantSnapshotRow(t, tenantA, "key-a2", rollupBucketDay, "2026-07-22", "gpt-5", 1, 4, 40, now)
	seedTenantSnapshotRow(t, tenantA, "key-a1", rollupBucketDay, "2026-07-20", "claude-opus-4-5", 10, 2, 200, now)
	seedTenantSnapshotRow(t, tenantA, "key-a3", rollupBucketDay, "2026-07-22", "claude-opus-4-5", 3, 1, 30, now)
	seedTenantSnapshotRow(t, tenantA, "key-a1", rollupBucketQuotaMinuteUTC, "2026-07-22T11:00", "gpt-5", 2, 2, 20, now)
	seedTenantSnapshotRow(t, tenantA, "key-a1", rollupBucketLifetime, rollupLifetimeStart, "claude-opus-4-5", 20, 5, 500, now)
	seedTenantSnapshotRow(t, tenantB, "key-b1", rollupBucketDay, "2026-07-22", "gpt-5", 9, 1, 900, now)
	seedFiveHourAnchor(t, tenantA, periodResetSubjectTenant, tenantA, "2026-07-22T10:00")

	snapshots, err := QueryTenantQuotaUsageSnapshotsAt([]string{tenantA, tenantB}, now)
	if err != nil {
		t.Fatalf("tenant snapshot: %v", err)
	}
	a := snapshots[tenantA]
	if a.Total.Value(quota.MetricCost, quota.PeriodDay) != 9 || a.Total.Value(quota.MetricRequests, quota.PeriodDay) != 6 {
		t.Fatalf("tenant A day = %+v", a.Total)
	}
	if a.Total.Value(quota.MetricTokens, quota.PeriodDay) != 170 {
		t.Fatalf("tenant A day tokens = %v, want 170", a.Total.Value(quota.MetricTokens, quota.PeriodDay))
	}
	if a.Total.Value(quota.MetricCost, quota.PeriodWeek) != 19 || a.Total.Value(quota.MetricCost, quota.PeriodMonth) != 19 {
		t.Fatalf("tenant A week/month = %+v", a.Total)
	}
	if a.Total.Value(quota.MetricCost, quota.PeriodLifetime) != 20 || a.Total.Value(quota.MetricRequests, quota.PeriodLifetime) != 5 {
		t.Fatalf("tenant A lifetime = %+v", a.Total)
	}
	if a.Total.Value(quota.MetricCost, quota.PeriodFiveHour) != 2 || a.Total.Value(quota.MetricRequests, quota.PeriodFiveHour) != 2 {
		t.Fatalf("tenant A 5h = %+v", a.Total)
	}
	if a.FiveHourWindowStart.IsZero() {
		t.Fatal("tenant A 5h window start is missing")
	}
	b := snapshots[tenantB]
	if b.Total.Value(quota.MetricCost, quota.PeriodDay) != 9 || b.Total.Value(quota.MetricRequests, quota.PeriodDay) != 1 {
		t.Fatalf("tenant B snapshot leaked/incorrect: %+v", b.Total)
	}
}
