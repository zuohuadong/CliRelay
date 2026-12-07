#!/usr/bin/env bash
# Give a node its own copy of the shared database through logical replication.
#
# Today one node serves the gateway and the database both nodes use; this script
# removes the "if that machine's database dies, both nodes stop" property. The
# node gets a local PostgreSQL 19 holding a full logical replica of the shared
# database, kept current by a subscription, and stays on the shared database until
# someone runs failover-to-local-replica.sh.
#
#   ./setup-logical-replica.sh \
#       --host 101.33.66.165 --publisher-host 43.155.174.85 \
#       --publisher-dsn 'host=172.18.0.1 port=15432 dbname=cliproxy user=cliproxy password=… sslmode=disable'
#
# --publisher-dsn must be the address *seen from the subscriber* (here the SSH
# tunnel the subscriber already runs). Re-running the script is safe: it replaces a
# stale container and re-creates the subscription.
set -euo pipefail

HOST=""
PUB_HOST=""
PUB_DSN=""
PUBLICATION="clirelay_all"
SUBSCRIPTION="clirelay_pub"
DB="cliproxy"
DB_USER="cliproxy"
CONTAINER="clirelay-postgres-local"
NETWORK="clirelay_default"
PROJECT_DIR="/opt/clirelay"
SKIP_COPY=0
FORCE=0
SSH_OPTS=(-4 -o IPQoS=none -o Compression=no)

while [ $# -gt 0 ]; do
  case "$1" in
    --host) HOST="$2"; shift 2;;
    --host=*) HOST="${1#*=}"; shift;;
    --publisher-host) PUB_HOST="$2"; shift 2;;
    --publisher-host=*) PUB_HOST="${1#*=}"; shift;;
    --publisher-dsn) PUB_DSN="$2"; shift 2;;
    --publisher-dsn=*) PUB_DSN="${1#*=}"; shift;;
    --container) CONTAINER="$2"; shift 2;;
    --network) NETWORK="$2"; shift 2;;
    --skip-copy) SKIP_COPY=1; shift;;
    --force) FORCE=1; shift;;
    -h|--help) sed -n '2,21p' "$0"; exit 0;;
    *) echo "unknown argument: $1" >&2; exit 2;;
  esac
done
[ -n "$HOST" ] || { echo "--host is required" >&2; exit 2; }
[ -n "$PUB_HOST" ] || { echo "--publisher-host is required" >&2; exit 2; }
[ -n "$PUB_DSN" ] || { echo "--publisher-dsn is required" >&2; exit 2; }

sub_ssh() { ssh "${SSH_OPTS[@]}" "root@${HOST}" "$@"; }
pub_ssh() { ssh "${SSH_OPTS[@]}" "root@${PUB_HOST}" "$@"; }

echo "== publisher: logical decoding and a publication"
pub_ssh 'set -e
su - postgres -c "psql -q -c \"ALTER SYSTEM SET wal_level = '"'"'logical'"'"';\"" >/dev/null
su - postgres -c "psql -q -c \"SELECT pg_reload_conf();\"" >/dev/null
su - postgres -c "psql -At -c \"show wal_level;\""
su - postgres -c "psql -q -c \"ALTER ROLE '"${DB_USER}"' WITH REPLICATION;\""
su - postgres -c "psql -d '"${DB}"' -q -c \"DROP PUBLICATION IF EXISTS '"${PUBLICATION}"';\"" 2>/dev/null || true
su - postgres -c "psql -d '"${DB}"' -q -c \"CREATE PUBLICATION '"${PUBLICATION}"' FOR ALL TABLES;\""
su - postgres -c "psql -d '"${DB}"' -At -c \"select pubname||'"'"' all_tables='"'"'||puballtables from pg_publication where pubname='"'"''"${PUBLICATION}"''"'"';\""'

if [ "$FORCE" = "0" ]; then
  ready=$(sub_ssh 'docker exec '"${CONTAINER}"' psql -At -U '"${DB_USER}"' -d '"${DB}"' -c "select count(*) from pg_subscription_rel where srsubstate = '"'"'r'"'"';" 2>/dev/null || echo 0')
  if [ "${ready:-0}" -gt 0 ]; then
    echo "a replica with ${ready} ready table(s) already exists on ${HOST}; pass --force to replace it" >&2
    exit 1
  fi
fi

echo "== subscriber: local PostgreSQL 19"
sub_ssh 'set -e
PW=$(grep -E '"'"'^CLIRELAY_POSTGRES_PASSWORD='"'"' /opt/clirelay/.env | cut -d= -f2-)
docker rm -f '"${CONTAINER}"' >/dev/null 2>&1 || true
rm -rf /opt/clirelay/postgres-data
docker run -d --name '"${CONTAINER}"' --network '"${NETWORK}"' --network-alias '"${CONTAINER}"' \
  -e POSTGRES_DB='"${DB}"' -e POSTGRES_USER='"${DB_USER}"' -e POSTGRES_PASSWORD="$PW" \
  -v /opt/clirelay/postgres-data:/var/lib/postgresql postgres:19-alpine >/dev/null
for i in $(seq 1 45); do sleep 2; docker exec '"${CONTAINER}"' pg_isready -U '"${DB_USER}"' -d '"${DB}"' >/dev/null 2>&1 && break; done
docker exec '"${CONTAINER}"' pg_isready -U '"${DB_USER}"' -d '"${DB}"' >/dev/null'

echo "== subscriber: schema, then the subscription (logical replication does not copy DDL)"
TMP=$(mktemp)
pub_ssh "su - postgres -c 'pg_dump --schema-only -d ${DB}'" | gzip -1 > "$TMP"
sub_ssh 'gunzip -c | docker exec -i '"${CONTAINER}"' psql -q -U '"${DB_USER}"' -d '"${DB}"' -f - >/dev/null' < "$TMP"
rm -f "$TMP"
sub_ssh 'docker exec '"${CONTAINER}"' psql -At -U '"${DB_USER}"' -d '"${DB}"' -c "select count(*) from pg_class c join pg_namespace n on n.oid=c.relnamespace where n.nspname='"'"'public'"'"' and c.relkind='"'"'r'"'"';"'

echo "== publisher: drop the slot left behind by a replaced replica"
# The old container took its subscription database with it, so the slot is now
# inactive and only holds WAL. Dropping it here keeps the new subscription from
# failing with "replication slot already exists".
pub_ssh 'su - postgres -c "psql -At -c \"select pg_drop_replication_slot(slot_name) from pg_replication_slots where slot_name = '"'"'"${SUBSCRIPTION}"'"'"' and not active;\""' 2>/dev/null || true

echo "== subscriber: subscription"
cat > /tmp/setup-subscription.sql <<SQL
\set ON_ERROR_STOP on
CREATE SUBSCRIPTION ${SUBSCRIPTION}
  CONNECTION '${PUB_DSN}'
  PUBLICATION ${PUBLICATION}
  WITH (copy_data = $( [ "$SKIP_COPY" = "1" ] && echo false || echo true ));
SQL
scp "${SSH_OPTS[@]}" /tmp/setup-subscription.sql "root@${HOST}:/root/setup-subscription.sql" >/dev/null
rm -f /tmp/setup-subscription.sql
sub_ssh 'set -e
PW=$(grep -E '"'"'^CLIRELAY_POSTGRES_PASSWORD='"'"' /opt/clirelay/.env | cut -d= -f2-)
systemctl reset-failed pgsub 2>/dev/null || true
systemd-run --unit=pgsub --collect bash -c "docker exec -i '"${CONTAINER}"' psql -U '"${DB_USER}"' -d '"${DB}"' -f - < /root/setup-subscription.sql > /root/pgsub.log 2>&1" >/dev/null
sleep 20
tail -3 /root/pgsub.log 2>/dev/null || true
docker exec '"${CONTAINER}"' psql -At -U '"${DB_USER}"' -d '"${DB}"' -c "select subname||'"'"' enabled='"'"'||subenabled from pg_subscription;"'

cat <<NOTE

Replica created. Watch the initial copy until every table reports 'r':

  ssh root@${HOST} "docker exec ${CONTAINER} psql -U ${DB_USER} -d ${DB} \\
    -c \\"select srsubstate, count(*) from pg_subscription_rel group by 1\\""

Promote the node onto this copy when a failure needs it:

  ./failover-to-local-replica.sh --host ${HOST} --domain https://<the node's domain>
NOTE
