package postgres

// tenantQuotaLimitsSQL adds the per-tenant quota matrix. Limits are stored as
// a JSON document of quota.Matrix (cost/requests/tokens × five windows), and
// a missing row means unlimited. The table cascades with the tenant so a
// deleted tenant never leaves limits behind for a reused id.
const tenantQuotaLimitsSQL = `
CREATE TABLE IF NOT EXISTS tenant_quota_limits (
  tenant_id  UUID PRIMARY KEY REFERENCES tenants(id) ON DELETE CASCADE,
  limits     TEXT NOT NULL DEFAULT '{}',
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
`
