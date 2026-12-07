# PostgreSQL Runtime

## Runtime boundary

CliRelay runs exclusively on PostgreSQL 15+ and Ent ORM.

- PostgreSQL is the only runtime data source: application data, request logs, usage rollups, cluster-wide rate limits and concurrency slots, session affinity, synthetic identifiers, login throttles, auto-ban counters and the usage snapshot.
- No other server is required for any of it.
- The application entrypoint does not scan for legacy database files and does not run a data importer at startup, health checks, blue-green deploys, or OTA updates.
- Stack upgrades remove a stale `clirelay-migrate` service and leftover `CLIRELAY_SQLITE_*` application environment entries from old compose files. They do not delete files on disk.

For Docker Compose deployments:

```bash
docker compose up -d
```

The stack starts `clirelay-init`, PostgreSQL, the application, and `clirelay-updater`. OTA state is stored by the updater in `.clirelay-updater-status.json` and streamed to the management API through SSE.

## Old Compose and updater transition

For a deployment that still uses an old compose file:

1. Back up `docker-compose.yml`, `.env`, and PostgreSQL data.
2. Replace `docker-compose.yml` with the current repository version.
3. Start the runtime dependencies and updater:

   ```bash
   docker compose up -d postgres clirelay-updater
   ```

4. Start or recreate the application service.

An updater sidecar from a release that predates the SSE protocol must be recreated once:

```bash
docker compose up -d --force-recreate clirelay-updater
```

After that transition, the management panel receives real updater snapshots and can recover after API-container restarts or temporary SSE disconnects.

## PostgreSQL 19

The public nodes run PostgreSQL 19 (PGDG) as of 2026-12: `pg_upgradecluster -m
link` from the distribution's 17 keeps the outage to seconds, and
`deploy/public-vps/postgres-19-tuning.sql` applies the settings a
gateway-and-database-on-one-machine deployment needs (shared buffers, NVMe costs,
zstd WAL, lz4 TOAST, parallel autovacuum).

Two 19 features are used in day-to-day operation:

- `REPACK (CONCURRENTLY) public.request_logs` reclaims the space a large prune
  leaves behind without blocking writes (rows removed, then re-imported, leave the
  table several gigabytes larger than its live set). It is not `REPACK ... TABLE`,
  which is a syntax error.
- Logical replication of sequence values makes it practical to replace the current
  shared-database tunnel between two nodes with per-node databases kept in sync.

## Removing the shared database as a single point of failure

One node serves the gateway and the database both nodes use. That is a single
point of failure: if that database stops, both nodes stop. The fix is a logical
replica on the other node, kept current by a subscription to a `FOR ALL TABLES`
publication, with the gateway still pointed at the shared database until a failure
needs the switch.

`deploy/public-vps/setup-logical-replica.sh` builds it (publication, `REPLICATION`
role attribute, schema copy — logical replication does not copy DDL — and the
subscription), and `deploy/public-vps/failover-to-local-replica.sh` promotes it:
the script refuses while any table is still copying, detaches the subscription
even when the publisher is unreachable, reseeds every sequence from its table's
`max(id)` so a new insert cannot collide with a copied row, then repoints the
gateway and verifies `readyz`.

PostgreSQL 19 makes this practical: a logical slot can be created at
`wal_level = replica` without a restart, and sequence values replicate with the
tables.

## Validation

Run the repository tests:

```bash
rtk go test ./cmd/updater -count=1
rtk go test ./internal/management/updateflow ./internal/api/handlers/management -count=1
rtk go test ./internal/storage/postgres/... ./internal/usage -count=1
rtk go test ./...
```

With integration services available:

```bash
CLIRELAY_POSTGRES_TEST_DSN='postgres://cliproxy:cliproxy@127.0.0.1:55432/cliproxy?sslmode=disable' \
rtk go test ./internal/usage -run TestPostgresRuntimeDataStackIntegration -count=1 -v
```
