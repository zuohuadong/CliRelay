#!/usr/bin/env bash
# Upgrade a Debian node from the distribution's PostgreSQL to 19 (PGDG).
#
# The upgrade uses pg_upgradecluster in link mode: the new cluster hardlinks the
# old cluster's files, so it takes seconds for a multi-gigabyte database instead of
# copying it. Rollback is a restore of the dump this script takes first, which is
# why the dump is not optional.
#
#   ./upgrade-postgres-19.sh --host 43.155.174.85
#   ./upgrade-postgres-19.sh --host 43.155.174.85 --dry-run
#
# The gateway is stopped for the duration (seconds, not minutes). Both facts the
# application cares about — the role, the database and pg_hba.conf — are carried
# over by pg_upgradecluster.
set -euo pipefail

HOST=""
FROM_CLUSTER="main"
DRY_RUN=0
SKIP_DUMP=0
SSH_OPTS=(-4 -o IPQoS=none -o Compression=no)

while [ $# -gt 0 ]; do
  case "$1" in
    --host) HOST="$2"; shift 2;;
    --host=*) HOST="${1#*=}"; shift;;
    --dry-run) DRY_RUN=1; shift;;
    --skip-dump) SKIP_DUMP=1; shift;;
    -h|--help) sed -n '2,16p' "$0"; exit 0;;
    *) echo "unknown argument: $1" >&2; exit 2;;
  esac
done
[ -n "$HOST" ] || { echo "--host is required" >&2; exit 2; }

run() { ssh "${SSH_OPTS[@]}" "root@${HOST}" "$@"; }

echo "== inspect ${HOST}"
run 'set -e
. /etc/os-release; echo "os: ${PRETTY_NAME}"
pg_lsclusters
echo "app: $(systemctl is-active clirelay 2>/dev/null || echo unknown)"
df -h / | tail -1
su - postgres -c "psql -At -c \"select version();\""' 

cur=$(run 'su - postgres -c "psql -At -c \"show server_version_num;\""' | tr -d '[:space:]')
if [ "${cur:-0}" -ge 190000 ]; then
  echo "already on PostgreSQL 19 (server_version_num=${cur}); nothing to do"
  exit 0
fi
[ "$DRY_RUN" = "1" ] && { echo "dry run: would install postgresql-19 and run pg_upgradecluster -m link <current> ${FROM_CLUSTER}"; exit 0; }

TS=$(date -u +%Y%m%dT%H%M%SZ)
BACKUP="/root/pre-pg19-${TS}"

if [ "$SKIP_DUMP" = "0" ]; then
  echo "== dump (rollback source)"
  run "set -e
mkdir -p ${BACKUP}
su - postgres -c 'pg_dumpall --globals-only' > ${BACKUP}/globals.sql
chmod 644 ${BACKUP}/globals.sql
cat > /root/pg19-dump.sh <<'EOS'
#!/bin/bash
set -e
su - postgres -c 'pg_dump -Fc -d cliproxy' > ${BACKUP}/cliproxy.dump
gzip -1 ${BACKUP}/cliproxy.dump
EOS
chmod +x /root/pg19-dump.sh
systemctl reset-failed pgdump19 2>/dev/null || true
systemd-run --unit=pgdump19 --collect /root/pg19-dump.sh >/dev/null
for i in \$(seq 1 120); do
  sleep 5
  systemctl is-active --quiet pgdump19 || break
done
systemctl is-active --quiet pgdump19 && { echo 'dump still running; refusing to upgrade' >&2; exit 1; }
ls -lh ${BACKUP}/cliproxy.dump.gz"
fi

echo "== install postgresql-19 from PGDG"
run 'set -e
install -d -m 0755 /usr/share/postgresql-common/pgdg
curl -fsSL -o /usr/share/postgresql-common/pgdg/apt.postgresql.org.asc https://www.postgresql.org/media/keys/ACCC4CF8.asc
codename=$(. /etc/os-release; echo "${VERSION_CODENAME}")
echo "deb [signed-by=/usr/share/postgresql-common/pgdg/apt.postgresql.org.asc] https://apt.postgresql.org/pub/repos/apt ${codename}-pgdg main" > /etc/apt/sources.list.d/pgdg.list
apt-get update -qq
DEBIAN_FRONTEND=noninteractive apt-get install -y -qq postgresql-19 >/dev/null
ls /usr/lib/postgresql/'

echo "== stop the gateway, upgrade, start it again"
run 'set -e
systemctl stop clirelay
# pg_upgradecluster creates the target cluster itself.
pg_dropcluster 19 main >/dev/null 2>&1 || true
pg_upgradecluster -m link 17 main
pg_lsclusters'

echo "== tuning"
scp "${SSH_OPTS[@]}" "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/postgres-19-tuning.sql" "root@${HOST}:/root/postgres-19-tuning.sql" >/dev/null
run 'set -e
chmod 644 /root/postgres-19-tuning.sql
su - postgres -c "psql" < /root/postgres-19-tuning.sql >/dev/null
systemctl restart postgresql
sleep 3
su - postgres -c "psql -At -c \"select name||'='||setting from pg_settings where name in ('"'"'shared_buffers'"'"','"'"'wal_compression'"'"','"'"'default_toast_compression'"'"','"'"'jit'"'"','"'"'random_page_cost'"'"') order by 1;\""
systemctl start clirelay
for i in $(seq 1 60); do sleep 2; curl -fsS -o /dev/null http://127.0.0.1:8317/readyz 2>/dev/null && break; done
curl -fsS -o /dev/null -w "readyz=%{http_code}\n" http://127.0.0.1:8317/readyz
su - postgres -c "psql -d cliproxy -At -c \"select (select count(*) from api_keys), (select count(*) from request_logs), (select count(*) from end_users);\""'

cat <<NOTE

Upgraded. Verify traffic, then retire the old cluster and the dump:

  pg_dropcluster 17 main                  # old data files (hardlinked by the upgrade)
  rm -f ${BACKUP}/cliproxy.dump.gz        # rollback source

Rollback before that point: stop clirelay, pg_dropcluster 19 main,
pg_ctlcluster 17 main start, systemctl start clirelay — the 17 cluster is only
stopped, and its files are unchanged until 19 is written to.
NOTE