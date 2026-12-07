#!/usr/bin/env bash
# Put a node back onto the shared database after a failover.
#
# A promoted replica is authoritative for whatever it wrote while it was alone, so
# it cannot simply be re-attached: the shared database has to win again and the
# replica has to be rebuilt from it. This script does that in the safe order —
# gateway back onto the shared database first (so nothing new lands on the stale
# replica), then tunnel, then a fresh replica.
#
#   ./failback-to-shared-db.sh --host 101.33.66.165 --domain https://cliapi.029110.xyz \
#       --publisher-dsn 'host=172.18.0.1 port=15432 dbname=cliproxy user=cliproxy password=… sslmode=disable'
#
# Anything the node wrote while it was promoted and is not also in the shared
# database is lost by design: there is no conflict resolution to invent it back.
set -euo pipefail

HOST=""
DOMAIN=""
PUB_DSN=""
PUB_HOST="43.155.174.85"
PROJECT_DIR="/opt/clirelay"
TUNNEL_UNIT="clirelay-pg-tunnel"
SSH_OPTS=(-4 -o IPQoS=none -o Compression=no)

while [ $# -gt 0 ]; do
  case "$1" in
    --host) HOST="$2"; shift 2;;
    --host=*) HOST="${1#*=}"; shift;;
    --domain) DOMAIN="$2"; shift 2;;
    --domain=*) DOMAIN="${1#*=}"; shift;;
    --publisher-dsn) PUB_DSN="$2"; shift 2;;
    --publisher-dsn=*) PUB_DSN="${1#*=}"; shift;;
    --publisher-host) PUB_HOST="$2"; shift 2;;
    --project-dir) PROJECT_DIR="$2"; shift 2;;
    -h|--help) sed -n '2,19p' "$0"; exit 0;;
    *) echo "unknown argument: $1" >&2; exit 2;;
  esac
done
[ -n "$HOST" ] || { echo "--host is required" >&2; exit 2; }
[ -n "$PUB_DSN" ] || { echo "--publisher-dsn is required (as seen from the node)" >&2; exit 2; }

echo "== bring the tunnel back"
ssh "${SSH_OPTS[@]}" "root@${HOST}" "systemctl enable --now ${TUNNEL_UNIT} >/dev/null 2>&1 || true; sleep 3; systemctl is-active ${TUNNEL_UNIT}"

echo "== point the gateway back at the shared database"
ssh "${SSH_OPTS[@]}" "root@${HOST}" bash -s -- "$PROJECT_DIR" "$PUB_DSN" <<'REMOTE'
set -euo pipefail
PROJECT_DIR="$1"; PUB_DSN="$2"
cd "$PROJECT_DIR"
grep -E '^CLIRELAY_POSTGRES_DSN=' .env
cp .env "/root/.env.bak-failback-$(date -u +%Y%m%dT%H%M%SZ)"
sed -i "s|^CLIRELAY_POSTGRES_DSN=.*|CLIRELAY_POSTGRES_DSN=${PUB_DSN}|" .env
docker compose --env-file .env up -d --no-deps --force-recreate cli-proxy-api >/dev/null
for _ in $(seq 1 60); do sleep 2; curl -fsS -o /dev/null http://127.0.0.1:8317/readyz 2>/dev/null && break; done
curl -fsS -o /dev/null -w "readyz=%{http_code}\n" http://127.0.0.1:8317/readyz
REMOTE

echo "== rebuild the replica from the shared database"
"$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/setup-logical-replica.sh" \
  --host "$HOST" --publisher-host "$PUB_HOST" --publisher-dsn "$PUB_DSN" --force

[ -n "$DOMAIN" ] && { echo "== public check ${DOMAIN}/readyz"; curl -fsS -o /dev/null -w "readyz=%{http_code}\n" "${DOMAIN}/readyz"; }

cat <<'NOTE'

Back on the shared database with a fresh replica. Watch the copy finish:

  docker exec clirelay-postgres-local psql -U cliproxy -d cliproxy \
    -c "select srsubstate, count(*) from pg_subscription_rel group by 1"
NOTE
