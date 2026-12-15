package modelconfig

import (
	"database/sql"
	"strings"

	log "github.com/sirupsen/logrus"
)

func migrateModelConfigTenantSchema(db *sql.DB) {
	if db == nil || !sqliteColumnExists(db, "model_configs", "model_id") {
		return
	}
	tables := []struct {
		name, create, columns string
	}{
		{"model_configs", `CREATE TABLE model_configs (tenant_id TEXT NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001', model_id TEXT NOT NULL, owned_by TEXT NOT NULL DEFAULT '', display_name TEXT NOT NULL DEFAULT '', description TEXT NOT NULL DEFAULT '', enabled INTEGER NOT NULL DEFAULT 1, input_modalities TEXT NOT NULL DEFAULT '', output_modalities TEXT NOT NULL DEFAULT '', context_length INTEGER NOT NULL DEFAULT 0, max_completion_tokens INTEGER NOT NULL DEFAULT 0, supported_parameters TEXT NOT NULL DEFAULT '', reasoning TEXT NOT NULL DEFAULT '', knowledge_cutoff TEXT NOT NULL DEFAULT '', pricing_mode TEXT NOT NULL DEFAULT 'token', input_price_per_million REAL NOT NULL DEFAULT 0, output_price_per_million REAL NOT NULL DEFAULT 0, cached_price_per_million REAL NOT NULL DEFAULT 0, cache_read_price_per_million REAL NOT NULL DEFAULT 0, cache_write_price_per_million REAL NOT NULL DEFAULT 0, price_per_call REAL NOT NULL DEFAULT 0, source TEXT NOT NULL DEFAULT 'user', updated_at DATETIME NOT NULL, PRIMARY KEY (tenant_id, model_id))`, "tenant_id,model_id,owned_by,description,enabled,input_modalities,output_modalities,pricing_mode,input_price_per_million,output_price_per_million,cached_price_per_million,cache_read_price_per_million,cache_write_price_per_million,price_per_call,source,updated_at"},
		{"model_owner_presets", `CREATE TABLE model_owner_presets (tenant_id TEXT NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001', value TEXT NOT NULL, label TEXT NOT NULL DEFAULT '', description TEXT NOT NULL DEFAULT '', enabled INTEGER NOT NULL DEFAULT 1, updated_at DATETIME NOT NULL, PRIMARY KEY (tenant_id, value))`, "tenant_id,value,label,description,enabled,updated_at"},
		{"auth_group_model_owner_mappings", `CREATE TABLE auth_group_model_owner_mappings (tenant_id TEXT NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001', auth_group TEXT NOT NULL, owner TEXT NOT NULL DEFAULT '', updated_at DATETIME NOT NULL, PRIMARY KEY (tenant_id, auth_group))`, "tenant_id,auth_group,owner,updated_at"},
		{"model_openrouter_sync_state", `CREATE TABLE model_openrouter_sync_state (tenant_id TEXT NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001', id INTEGER NOT NULL CHECK(id = 1), enabled INTEGER NOT NULL DEFAULT 0, interval_minutes INTEGER NOT NULL DEFAULT 1440, last_sync_at TEXT NOT NULL DEFAULT '', last_success_at TEXT NOT NULL DEFAULT '', last_error TEXT NOT NULL DEFAULT '', last_seen INTEGER NOT NULL DEFAULT 0, last_added INTEGER NOT NULL DEFAULT 0, last_updated INTEGER NOT NULL DEFAULT 0, last_skipped INTEGER NOT NULL DEFAULT 0, updated_at DATETIME NOT NULL, PRIMARY KEY (tenant_id, id))`, "tenant_id,id,enabled,interval_minutes,last_sync_at,last_success_at,last_error,last_seen,last_added,last_updated,last_skipped,updated_at"},
	}
	for _, table := range tables {
		if !sqliteColumnExists(db, table.name, strings.Split(table.columns, ",")[1]) {
			continue
		}
		if sqliteCompositeTenantPrimaryKey(db, table.name) {
			continue
		}
		if err := rebuildTenantTable(db, table.name, table.create, table.columns); err != nil {
			log.Warnf("sqlite/modelconfig: migrate %s tenant schema: %v", table.name, err)
		}
	}
	_, _ = db.Exec("CREATE INDEX IF NOT EXISTS idx_model_configs_owned_by ON model_configs(tenant_id, owned_by)")
	_, _ = db.Exec("CREATE INDEX IF NOT EXISTS idx_auth_group_model_owner_mappings_owner ON auth_group_model_owner_mappings(tenant_id, owner)")
}

func sqliteCompositeTenantPrimaryKey(db *sql.DB, table string) bool {
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return true
	}
	defer rows.Close()
	tenantPK, otherPK := false, false
	for rows.Next() {
		var cid, notNull, pk int
		var name, typ string
		var def sql.NullString
		if rows.Scan(&cid, &name, &typ, &notNull, &def, &pk) != nil {
			return true
		}
		tenantPK = tenantPK || (name == "tenant_id" && pk > 0)
		otherPK = otherPK || (name != "tenant_id" && pk > 0)
	}
	return tenantPK && otherPK
}

func rebuildTenantTable(db *sql.DB, table, createSQL, columns string) error {
	hasTenant := sqliteColumnExists(db, table, "tenant_id")
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if !hasTenant {
		if _, err = tx.Exec("ALTER TABLE " + table + " ADD COLUMN tenant_id TEXT NOT NULL DEFAULT '00000000-0000-0000-0000-000000000001'"); err != nil {
			return err
		}
	}
	legacy := table + "_legacy"
	if _, err = tx.Exec("ALTER TABLE " + table + " RENAME TO " + legacy); err != nil {
		return err
	}
	if _, err = tx.Exec(createSQL); err != nil {
		return err
	}
	if _, err = tx.Exec("INSERT INTO " + table + "(" + columns + ") SELECT " + columns + " FROM " + legacy); err != nil {
		return err
	}
	if _, err = tx.Exec("DROP TABLE " + legacy); err != nil {
		return err
	}
	return tx.Commit()
}
