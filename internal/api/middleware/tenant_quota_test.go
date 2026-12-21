package middleware

import (
	"net/http"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/accesspolicy"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota/inflight"
)

// A tenant-wide quota applies across every API key of the tenant: even a key
// with no limits of its own is refused while the tenant's usage is at its
// ceiling, and an admitted request reserves against the same tenant budget.
func TestTenantQuotaLimitsApplyAcrossKeys(t *testing.T) {
	resetQuotaMiddlewareState(t)
	limits := quota.Matrix{}
	limits.Set(quota.MetricCost, quota.PeriodDay, 10)
	policy := &accesspolicy.Policy{TenantID: "tenant-1", TenantLimits: limits}
	accesspolicy.Publish(map[string]*accesspolicy.Policy{contractKey: policy})
	used := 8.0
	prevTenant := queryTenantSnapshotFunc
	queryTenantSnapshotFunc = func(tenantID string) (quota.UsageSnapshot, error) {
		if tenantID != "tenant-1" {
			t.Fatalf("tenant snapshot read for %q", tenantID)
		}
		snapshot := quota.UsageSnapshot{Models: map[string]quota.Matrix{}}
		snapshot.Total.Set(quota.MetricCost, quota.PeriodDay, used)
		return snapshot, nil
	}
	t.Cleanup(func() {
		accesspolicy.Publish(nil)
		queryTenantSnapshotFunc = prevTenant
	})

	b := newBurst(t, map[string]map[string]string{
		contractKey: {"tenant-id": "tenant-1", "api-key-id": "key-without-limits"},
	})
	// A plain key with no quota of its own is admitted while the tenant is
	// below its ceiling.
	assertAdmitted(t, b.send(contractKey, "gpt-5"))

	// A request already in flight counts its estimated cost toward the tenant
	// ceiling; with usage at 9.5 and a $1 estimate, the next request is refused.
	used = 9.5
	teach(inflight.Owner{Tenant: inflight.TenantName("tenant-1")}, 1, 100)
	first := b.hold(contractKey, "gpt-5", false)
	rec := b.send(contractKey, "gpt-5")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429: %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("X-CliRelay-Quota-Scope"); got != "tenant" {
		t.Fatalf("quota scope = %q, want tenant", got)
	}
	if got := rec.Header().Get("X-CliRelay-Quota-Period"); got != "day" {
		t.Fatalf("quota period = %q, want day", got)
	}
	first.finish(t)
}
