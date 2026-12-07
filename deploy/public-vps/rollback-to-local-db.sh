#!/usr/bin/env bash
# Roll one Docker CliRelay node back onto its own local PostgreSQL.
#
# A node that was moved onto a shared database (see the SSH tunnel unit it runs,
# `clirelay-pg-tunnel`) keeps a dump of its own database from before the switch.
# This script rebuilds that database from the dump, points the gateway at it again
# and stops the tunnel, so the node becomes independent in a few minutes.
#
#   ./rollback-to-local-db.sh --host 101.33.66.165 --domain https://cliapi.029110.xyz
#
# It never touches data on the shared server: the node simply stops using it. The
# reverse direction (back onto the shared database) is the pair of steps printed
# at the end of a successful run.
set -euo pipefail

HOST=""
DOMAIN=""
PROJECT_DIR="/opt/clirelay"
DUMP=""
LOCAL_PASSWORD=""
CONTAINER="clirelay-postgres-local"
NETWORK=""
DRY_RUN=0
SSH_OPTS=(-4 -o IPQoS=none -o Compression=no)

while [ $# -gt 0 ]; do
  case "$1" in
    --host) HOST="$2"; shift 2;;
    --host=*) HOST="${1#*=}"; shift;;
    --domain) DOMAIN="$2"; shift 2;;
    --domain=*) DOMAIN="${1#*=}"; shift;;
    --project-dir) PROJECT_DIR="$2"; shift 2;;
    --dump) DUMP="$2"; shift 2;;
    --password) LOCAL_PASSWORD="$2"; shift 2;;
    --dry-run) DRY_RUN=1; shift;;
    -h|--help) sed -n '2,17p' "$0"; exit 0;;
    *) echo "unknown argument: $1" >&2; exit 2;;
  esac
done
[ -n "$HOST" ] || { echo "--host is required" >&2; exit 2; }
[ -n "$DOMAIN" ] || { echo "--domain is required (used for the post-switch check)" >&2; exit 2; }

q() { printf '%q' "$1"; }

emit_remote() {
  # Values are shell-quoted into the script: an empty argument cannot survive the
  # way ssh joins its command words, so nothing is passed positionally.
  cat <<REMOTE
set -euo pipefail
PROJECT_DIR=$(q "$PROJECT_DIR")
DUMP=$(q "$DUMP")
CONTAINER=$(q "${CONTAINER:-clirelay-postgres-local}")
NETWORK=$(q "$NETWORK")
LOCAL_PASSWORD=$(q "$LOCAL_PASSWORD")
DRY=$(q "$DRY_RUN")
DOMAIN=$(q "$DOMAIN")
REMOTE

  if [ "$DRY_RUN" = "1" ]; then
    cat <<'REMOTE'
cd "$PROJECT_DIR"
dump=${DUMP:-$(ls -t /root/prechange-*/029110-db.sql.gz /root/prechange-*/*-db.sql.gz 2>/dev/null | head -1)}
echo "project:  $PROJECT_DIR"
echo "dump:     ${dump:-<missing>}"
echo "image:    $(grep -E '^CLI_PROXY_IMAGE=' .env | cut -d= -f2-)"
echo "network:  ${NETWORK:-$(docker inspect cli-proxy-api --format '{{range $k, $v := .NetworkSettings.Networks}}{{$k}}{{end}}')}"
echo "current DSN host: $(grep -E '^CLIRELAY_POSTGRES_DSN=' .env | sed -E 's#.*@([^/]+)/.*#\1#')"
echo "dry run: would restore the dump into a fresh '$CONTAINER', point the gateway at it and stop the tunnel"
REMOTE
    return
  fi

  cat <<'REMOTE'
cd "$PROJECT_DIR"

dump=${DUMP:-$(ls -t /root/prechange-*/029110-db.sql.gz /root/prechange-*/*-db.sql.gz 2>/dev/null | head -1)}
[ -n "${dump:-}" ] && [ -f "$dump" ] || { echo "no database dump found; pass --dump" >&2; exit 1; }

# The credentials the node used before the switch live in the pre-switch .env.
if [ -z "${LOCAL_PASSWORD:-}" ]; then
  LOCAL_PASSWORD=$(grep -hE '^CLIRELAY_POSTGRES_PASSWORD=' /root/.env.bak-pgswitch-* 2>/dev/null | tail -1 | cut -d= -f2- || true)
fi
if [ -z "${LOCAL_PASSWORD:-}" ]; then
  LOCAL_PASSWORD=$(grep -E '^CLIRELAY_POSTGRES_PASSWORD=' .env | cut -d= -f2- || true)
fi
[ -n "${LOCAL_PASSWORD:-}" ] || { echo "cannot determine the local postgres password; pass --password" >&2; exit 1; }

DB=$(grep -E '^CLIRELAY_POSTGRES_DB=' .env | cut -d= -f2-)
USER_NAME=$(grep -E '^CLIRELAY_POSTGRES_USER=' .env | cut -d= -f2-)
[ -n "$NETWORK" ] || NETWORK=$(docker inspect cli-proxy-api --format '{{range $k, $v := .NetworkSettings.Networks}}{{$k}}{{end}}')
[ -n "$NETWORK" ] || { echo "cannot determine the compose network" >&2; exit 1; }
SHARED_DSN=$(grep -E '^CLIRELAY_POSTGRES_DSN=' .env | cut -d= -f2-)

echo "dump:      $dump"
echo "database:  $DB (user $USER_NAME, network $NETWORK)"

# The restored database is roughly the dump size inflated; refuse to start on a
# filesystem that cannot hold it. /tmp is a small tmpfs on these hosts, so the
# data directory is always under the project directory.
avail_mb=$(df -Pm "$PROJECT_DIR" | awk 'NR==2 {print $4}')
[ "${avail_mb:-0}" -ge 12288 ] || { echo "need at least 12GB free under $PROJECT_DIR (have ${avail_mb:-0}MB)" >&2; exit 1; }

mkdir -p "$PROJECT_DIR/postgres-data-restore"
if [ -n "$(ls -A "$PROJECT_DIR/postgres-data-restore" 2>/dev/null)" ]; then
  echo "postgres-data-restore is not empty; move it away first" >&2
  exit 1
fi

docker rm -f "$CONTAINER" >/dev/null 2>&1 || true
# Standalone container on the compose network, with the alias the gateway's DSN
# expects, so nothing else in the compose file has to change.
docker run -d --name "$CONTAINER" --network "$NETWORK" --network-alias postgres   -e POSTGRES_DB="$DB" -e POSTGRES_USER="$USER_NAME" -e POSTGRES_PASSWORD="$LOCAL_PASSWORD"   -v "$PROJECT_DIR/postgres-data-restore:/var/lib/postgresql"   postgres:19-alpine >/dev/null

for _ in $(seq 1 60); do
  sleep 2
  if docker exec "$CONTAINER" pg_isready -U "$USER_NAME" -d "$DB" >/dev/null 2>&1; then break; fi
done
docker exec "$CONTAINER" pg_isready -U "$USER_NAME" -d "$DB" >/dev/null || { echo "local postgres did not start" >&2; exit 1; }

echo "== restoring $dump"
zcat "$dump" | docker exec -i -e PGPASSWORD="$LOCAL_PASSWORD" "$CONTAINER"   psql -q -U "$USER_NAME" -d "$DB" -f - >/root/rollback-restore.log 2>&1 || true
echo "restore errors: $(grep -c 'ERROR' /root/rollback-restore.log 2>/dev/null || echo 0)"
restored=$(docker exec -e PGPASSWORD="$LOCAL_PASSWORD" "$CONTAINER"   psql -At -U "$USER_NAME" -d "$DB" -c "select count(*) from api_keys" 2>/dev/null || echo 0)
echo "api_keys in the restored database: $restored"
[ "${restored:-0}" -gt 0 ] || { echo "the restore produced no api_keys; leaving the gateway on the shared database" >&2; exit 1; }

cp .env "/root/.env.bak-rollback-$(date -u +%Y%m%dT%H%M%SZ)"
sed -i "s|^CLIRELAY_POSTGRES_DSN=.*|CLIRELAY_POSTGRES_DSN=postgres://${USER_NAME}:${LOCAL_PASSWORD}@postgres:5432/${DB}?sslmode=disable|" .env
docker compose --env-file .env up -d --no-deps --force-recreate cli-proxy-api >/dev/null

for _ in $(seq 1 60); do
  sleep 2
  if curl -fsS -o /dev/null http://127.0.0.1:8317/readyz 2>/dev/null; then break; fi
done
if ! curl -fsS -o /dev/null http://127.0.0.1:8317/readyz; then
  echo "gateway did not come back up; restoring the previous .env" >&2
  ls -t /root/.env.bak-rollback-* | head -1 | xargs -I{} cp {} .env
  docker compose --env-file .env up -d --no-deps --force-recreate cli-proxy-api >/dev/null
  exit 1
fi

systemctl disable --now clirelay-pg-tunnel >/dev/null 2>&1 || true
echo "tunnel:    $(systemctl is-active clirelay-pg-tunnel 2>/dev/null || echo inactive)"
echo "shared DSN was: $SHARED_DSN"
REMOTE
}

emit_remote | ssh "${SSH_OPTS[@]}" "root@${HOST}" bash -s
if [ "$DRY_RUN" = "1" ]; then
  exit 0
fi

echo "== public check ${DOMAIN}/readyz"
curl -fsS -o /dev/null -w "readyz=%{http_code}\n" "${DOMAIN}/readyz"
curl -fsS -D- -o /dev/null "${DOMAIN}/readyz" | tr -d '\r' | grep -i '^x-cpa-version' || true
cat <<'NOTE'

Done: this node now reads its own database and the shared server is untouched.
To switch it back onto the shared database later:

  systemctl enable --now clirelay-pg-tunnel                     # on the node
  sed -i 's|^CLIRELAY_POSTGRES_DSN=.*|CLIRELAY_POSTGRES_DSN=<shared DSN>|' /opt/clirelay/.env
  docker compose --env-file .env up -d --no-deps --force-recreate cli-proxy-api

and drop the standalone container once the shared database is authoritative again:
  docker rm -f clirelay-postgres-local
NOTE