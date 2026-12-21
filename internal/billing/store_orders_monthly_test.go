package billing

import (
	"context"
	"testing"
	"time"
)

func TestTenantMonthlyBillsAggregatesRecentMonthsPerTenant(t *testing.T) {
	db := openBillingTestDB(t)
	store := NewStore(db)
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

	insert := func(orderNo, tenantID string, cents int, status OrderStatus, paidAt string, createdAt time.Time) {
		t.Helper()
		var paid any
		if paidAt != "" {
			paid = paidAt
		}
		if _, err := db.Exec(`
			INSERT INTO billing_orders
				(id, order_no, tenant_id, target_kind, target_id, amount_cents, status, expires_at, paid_at, created_at, updated_at)
			VALUES (?, ?, ?, 'api_key', 'key-1', ?, ?, ?, ?, ?, ?)
		`, "id-"+orderNo, orderNo, tenantID, cents, string(status),
			now.Add(time.Hour).Format(time.RFC3339), paid, createdAt.UTC().Format(time.RFC3339), createdAt.UTC().Format(time.RFC3339)); err != nil {
			t.Fatalf("insert order %s: %v", orderNo, err)
		}
	}

	insert("o-dec-1", "tenant-a", 10000, OrderStatusFulfilled, "2026-12-05T10:00:00Z", now)
	insert("o-dec-2", "tenant-a", 5000, OrderStatusPaid, "2026-12-10T10:00:00Z", now)
	insert("o-pending", "tenant-a", 9999, OrderStatusPending, "", now)
	insert("o-nov", "tenant-a", 7000, OrderStatusFulfilled, "2026-11-15T10:00:00Z", now)
	insert("o-jun", "tenant-a", 3000, OrderStatusFulfilled, "2026-06-30T10:00:00Z", now)
	// No paid_at: counts in the month of created_at, mirroring OrderStats.
	insert("o-created", "tenant-a", 4000, OrderStatusFulfilled, "", time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC))
	insert("o-other", "tenant-b", 8000, OrderStatusFulfilled, "2026-12-03T10:00:00Z", now)

	bills, err := store.TenantMonthlyBills(context.Background(), []string{"tenant-a", "tenant-b", "tenant-c", "tenant-a"}, 6, now)
	if err != nil {
		t.Fatalf("TenantMonthlyBills: %v", err)
	}
	a := bills["tenant-a"]
	if len(a) != 2 || a[0].Month != "2026-12" || a[1].Month != "2026-11" {
		t.Fatalf("tenant-a months = %+v, want 2026-12 and 2026-11", a)
	}
	if a[0].AmountCents != 19000 || a[0].PaidCount != 3 {
		t.Fatalf("tenant-a current month = %+v, want 19000 cents / 3 orders", a[0])
	}
	if a[1].AmountCents != 7000 || a[1].PaidCount != 1 {
		t.Fatalf("tenant-a previous month = %+v, want 7000 cents / 1 order", a[1])
	}
	b := bills["tenant-b"]
	if len(b) != 1 || b[0].Month != "2026-12" || b[0].AmountCents != 8000 || b[0].PaidCount != 1 {
		t.Fatalf("tenant-b bills = %+v", b)
	}
	c := bills["tenant-c"]
	if len(c) != 1 || c[0].Month != "2026-12" || c[0].AmountCents != 0 || c[0].PaidCount != 0 {
		t.Fatalf("tenant-c should still expose a zero current month: %+v", c)
	}
}
