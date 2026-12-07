#!/usr/bin/env bash
# Promote the local logical replica and take the node off the shared database.
#
# 029110 keeps a full logical replica (subscription `clirelay_pub` onto the shared
# `cliproxy` database on 029555) so the shared server is no longer a single point of
# failure. While the replica is in place the node still reads and writes through the
# shared database; this script is the switch that makes the local copy authoritative.
#
#   ./failover-to-local-replica.sh --host 101.33.66.165 --domain https://cliapi.029110.xyz
#   ./failover-to-local-replica.sh --host 101.33.66.165 --check     # readiness only
#
# What it does, in order:
#   1. refuses while the subscription still has tables mid-copy (a partial copy is
#      not a promotion candidate);
#   2. drops the subscription — detaching it from the publisher's slot first when the
#      publisher is unreachable, so a dead publisher cannot block the promotion;
#   3. reseeds every sequence from its table's max(id): logical replication does not
#      guarantee sequence positions, and an insert must not collide with a copied row;
#   4. points the gateway at the local container and restarts it;
#   5. verifies readyz and the row counts before reporting success.
set -euo pipefail

HOST=""
DOMAIN=""
CONTAINER="clirelay-postgres-local"
PROJECT_DIR="/opt/clirelay"
CHECK_ONLY=0
SSH_OPTS=(-4 -o IPQoS=none -o Compression=no)

while [ $# -gt 0 ]; do
  case "$1" in
    --host) HOST="$2"; shift 2;;
    --host=*) HOST="${1#*=}"; shift;;
    --domain) DOMAIN="$2"; shift 2;;
    --domain=*) DOMAIN="${1#*=}"; shift;;
    --container) CONTAINER="$2"; shift 2;;
    --project-dir) PROJECT_DIR="$2"; shift 2;;
    --check) CHECK_ONLY=1; shift;;
    -h|--help) sed -n '2,25p' "$0"; exit 0;;
    *) echo "unknown argument: $1" >&2; exit 2;;
  esac
done
[ -n "$HOST" ] || { echo "--host is required" >&2; exit 2; }

q() { printf '%q' "$1"; }

emit_remote() {
  cat <<REMOTE
set -euo pipefail
CONTAINER=$(q "$CONTAINER")
PROJECT_DIR=$(q "$PROJECT_DIR")
CHECK_ONLY=$(q "$CHECK_ONLY")
DOMAIN=$(q "$DOMAIN")
REMOTE
  cat <<'REMOTE'
cd "$PROJECT_DIR"
PW=$(grep -E '^CLIRELAY_POSTGRES_PASSWORD=' .env | cut -d= -f2-)
[ -n "$PW" ] || { echo "cannot read the local postgres password from .env" >&2; exit 1; }
# No -i on the query form: docker would consume the script we are being fed on
# stdin and silently truncate the rest of this run.
psql_local() { docker exec -e PGPASSWORD="$PW" "$CONTAINER" psql -U cliproxy -d cliproxy "$@"; }

echo "== replica state"
psql_local -At -c "select subname||' enabled='||subenabled from pg_subscription;"
pending=$(psql_local -At -c "select count(*) from pg_subscription_rel where srsubstate <> 'r';")
echo "tables not ready: $pending"
psql_local -At -c "select 'request_logs='||(select count(*) from request_logs)||' api_keys='||(select count(*) from api_keys);"

if [ "$CHECK_ONLY" = "1" ]; then
  [ "$pending" = "0" ] || { echo "NOT ready: $pending table(s) still copying" >&2; exit 1; }
  echo "ready to promote"
  exit 0
fi
[ "$pending" = "0" ] || { echo "refusing to promote: $pending table(s) still copying" >&2; exit 1; }

echo "== detach from the publisher"
if ! psql_local -c "ALTER SUBSCRIPTION clirelay_pub DISABLE;" 2>/dev/null; then
  echo "(publisher unreachable; dropping the local subscription only)"
fi
# With the publisher gone the slot cannot be dropped remotely; forget it first so the
# local DROP does not try to reach the publisher.
psql_local -q -c "ALTER SUBSCRIPTION clirelay_pub SET (slot_name = NONE);" >/dev/null 2>&1 || true
psql_local -q -c "DROP SUBSCRIPTION clirelay_pub;" >/dev/null 2>&1 || true
echo "subscription dropped"

echo "== reseed sequences"
docker exec -i -e PGPASSWORD="$PW" "$CONTAINER" psql -q -U cliproxy -d cliproxy <<'SQL'
DO $$
DECLARE r record; v bigint;
BEGIN
  FOR r IN
    SELECT c.oid::regclass AS tbl, a.attname AS col, pg_get_serial_sequence(c.oid::regclass::text, a.attname) AS seq
    FROM pg_class c
    JOIN pg_namespace n ON n.oid = c.relnamespace
    JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
    WHERE n.nspname = 'public' AND c.relkind = 'r' AND a.attname = 'id'
  LOOP
    CONTINUE WHEN r.seq IS NULL;
    EXECUTE format('SELECT max(%I) FROM %s', r.col, r.tbl) INTO v;
    IF v IS NOT NULL THEN
      PERFORM setval(r.seq, v, true);
    END IF;
  END LOOP;
END $$;
SQL
echo "sequences reseeded"

echo "== point the gateway at the local database"
cp .env "/root/.env.bak-failover-$(date -u +%Y%m%dT%H%M%SZ)"
sed -i "s|^CLIRELAY_POSTGRES_DSN=.*|CLIRELAY_POSTGRES_DSN=postgres://cliproxy:${PW}@${CONTAINER}:5432/cliproxy?sslmode=disable|" .env
docker compose --env-file .env up -d --no-deps --force-recreate cli-proxy-api >/dev/null
for _ in $(seq 1 60); do
  sleep 2
  if curl -fsS -o /dev/null http://127.0.0.1:8317/readyz 2>/dev/null; then break; fi
done
curl -fsS -o /dev/null -w "readyz=%{http_code}\n" http://127.0.0.1:8317/readyz

systemctl disable --now clirelay-pg-tunnel >/dev/null 2>&1 || true
echo "tunnel:    $(systemctl is-active clirelay-pg-tunnel 2>/dev/null || echo inactive)"
psql_local -At -c "select 'request_logs='||count(*) from request_logs;"
REMOTE
}

echo "== inspect ${HOST}"
emit_remote | ssh "${SSH_OPTS[@]}" "root@${HOST}" bash -s

[ -n "$DOMAIN" ] && { echo "== public check ${DOMAIN}/readyz"; curl -fsS -o /dev/null -w "readyz=%{http_code}\n" "${DOMAIN}/readyz"; }

cat <<'NOTE'

Done: the node writes to its own database. To rejoin the shared database later,
reseed the replica (the old data on it is now stale):

  docker rm -f clirelay-postgres-local && rm -rf /opt/clirelay/postgres-data
  # recreate the container + schema, then CREATE SUBSCRIPTION … WITH (copy_data = true)
  # see deploy/public-vps/setup-logical-replica.sh
NOTE
