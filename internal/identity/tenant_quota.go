package identity

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v6/internal/quota"
)

// Tenant quota limits live in their own table instead of columns on tenants:
// deployments upgrade through the versioned migration, while SQLite test
// fixtures can create the table lazily without changing every tenant fixture.
// A tenant with no row has no limits (unlimited), matching the zero matrix.
const tenantQuotaTableSQL = `
CREATE TABLE IF NOT EXISTS tenant_quota_limits (
  tenant_id  TEXT PRIMARY KEY,
  limits     TEXT NOT NULL DEFAULT '{}',
  updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
`

func ensureTenantQuotaTable(ctx context.Context, db *sql.DB) error {
	if db == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	_, err := db.ExecContext(ctx, tenantQuotaTableSQL)
	return err
}

func decodeTenantQuotaLimits(raw string) quota.Matrix {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "{}" || raw == "null" {
		return quota.Matrix{}
	}
	var limits quota.Matrix
	if err := json.Unmarshal([]byte(raw), &limits); err != nil {
		return quota.Matrix{}
	}
	normalized, err := quota.NormalizeMatrix(limits)
	if err != nil {
		return quota.Matrix{}
	}
	return normalized
}

func encodeTenantQuotaLimits(limits quota.Matrix) (string, error) {
	normalized, err := quota.NormalizeMatrix(limits)
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(normalized)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// readTenantQuotaLimits returns the tenant's stored limits. A missing table or
// row means no limits, which keeps older SQLite fixtures working.
func readTenantQuotaLimits(ctx context.Context, db *sql.DB, tenantID string) quota.Matrix {
	if db == nil || strings.TrimSpace(tenantID) == "" {
		return quota.Matrix{}
	}
	var raw string
	err := db.QueryRowContext(ctx, `SELECT limits FROM tenant_quota_limits WHERE tenant_id = ?`, tenantID).Scan(&raw)
	if err != nil {
		return quota.Matrix{}
	}
	return decodeTenantQuotaLimits(raw)
}

func writeTenantQuotaLimitsTx(ctx context.Context, tx *sql.Tx, tenantID string, limits quota.Matrix) error {
	encoded, err := encodeTenantQuotaLimits(limits)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO tenant_quota_limits (tenant_id, limits, updated_at)
		VALUES (?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT (tenant_id) DO UPDATE SET
		  limits = excluded.limits,
		  updated_at = CURRENT_TIMESTAMP
	`, tenantID, encoded)
	return err
}

// LoadTenantQuotaLimits reads every tenant's configured quota matrix in one
// query. Callers rebuilding API-key access policies use it so each key carries
// its tenant's limits without querying the tenant on the request path.
func LoadTenantQuotaLimits(ctx context.Context, db *sql.DB) (map[string]quota.Matrix, error) {
	out := map[string]quota.Matrix{}
	if db == nil {
		return out, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	rows, err := db.QueryContext(ctx, `SELECT tenant_id, limits FROM tenant_quota_limits`)
	if err != nil {
		if isMissingTableError(err) {
			return out, nil
		}
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var tenantID, raw string
		if err := rows.Scan(&tenantID, &raw); err != nil {
			return nil, err
		}
		tenantID = strings.TrimSpace(tenantID)
		if tenantID == "" {
			continue
		}
		out[tenantID] = decodeTenantQuotaLimits(raw)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// TenantQuotaLimits returns one tenant's configured limits from db.
func TenantQuotaLimits(ctx context.Context, db *sql.DB, tenantID string) (quota.Matrix, error) {
	if db == nil || strings.TrimSpace(tenantID) == "" {
		return quota.Matrix{}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var raw string
	err := db.QueryRowContext(ctx, `SELECT limits FROM tenant_quota_limits WHERE tenant_id = ?`, tenantID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || isMissingTableError(err) {
		return quota.Matrix{}, nil
	}
	if err != nil {
		return quota.Matrix{}, err
	}
	return decodeTenantQuotaLimits(raw), nil
}

func isMissingTableError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "no such table") ||
		strings.Contains(message, "does not exist") ||
		strings.Contains(message, "undefined table")
}
