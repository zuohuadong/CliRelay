#!/usr/bin/env bash
# Report whether the local replica is current enough to be promoted.
#
# Installed as a systemd timer on the node that holds the replica. It answers one
# question — "if the shared database died right now, how much would we lose?" — and
# logs it, so a promotion decision does not depend on someone remembering to run a
# command. It never promotes anything itself: a replica that silently takes over
# while the shared database is still serving other clients would split the writes.
#
# Exit codes: 0 ready, 1 not ready (still copying), 2 replica missing/broken.
set -euo pipefail

CONTAINER="${CONTAINER:-clirelay-postgres-local}"
DB_USER="${DB_USER:-cliproxy}"
DB="${DB:-cliproxy}"

PW=$(grep -E '^CLIRELAY_POSTGRES_PASSWORD=' /opt/clirelay/.env | cut -d= -f2-)
if ! docker inspect "$CONTAINER" >/dev/null 2>&1; then
  echo "replica-health: container ${CONTAINER} not found" >&2
  exit 2
fi
if ! docker exec -e PGPASSWORD="$PW" "$CONTAINER" psql -U "$DB_USER" -d "$DB" -At -c 'select 1' >/dev/null 2>&1; then
  echo "replica-health: cannot query ${CONTAINER}" >&2
  exit 2
fi

pending=$(docker exec -e PGPASSWORD="$PW" "$CONTAINER" psql -U "$DB_USER" -d "$DB" -At -c \
  "select count(*) from pg_subscription_rel where srsubstate <> 'r'" 2>/dev/null || echo 999)
enabled=$(docker exec -e PGPASSWORD="$PW" "$CONTAINER" psql -U "$DB_USER" -d "$DB" -At -c \
  "select coalesce(max(subenabled::int), 0) from pg_subscription where subname = 'clirelay_pub'" 2>/dev/null || echo 0)
# On the subscriber pg_current_wal_lsn() is its own WAL, so the lag that matters is
# what has been received but not yet applied, plus how long ago the publisher last
# spoke.
lag_bytes=$(docker exec -e PGPASSWORD="$PW" "$CONTAINER" psql -U "$DB_USER" -d "$DB" -At -c \
  "select coalesce(pg_wal_lsn_diff(latest_end_lsn, received_lsn)::bigint, -1) from pg_stat_subscription where subname = 'clirelay_pub'" 2>/dev/null || echo -1)
msg_age=$(docker exec -e PGPASSWORD="$PW" "$CONTAINER" psql -U "$DB_USER" -d "$DB" -At -c \
  "select coalesce(extract(epoch from (now() - last_msg_receipt_time))::bigint, -1) from pg_stat_subscription where subname = 'clirelay_pub'" 2>/dev/null || echo -1)

# Newest row the replica has, which is the number an operator actually cares about.
newest=$(docker exec -e PGPASSWORD="$PW" "$CONTAINER" psql -U "$DB_USER" -d "$DB" -At -c \
  "select coalesce(to_char(max(timestamp) AT TIME ZONE 'UTC', 'YYYY-MM-DD HH24:MI:SS') || 'Z', 'none') from request_logs" 2>/dev/null || echo unknown)

echo "replica-health: pending_tables=${pending} subscription_enabled=${enabled} unapplied_bytes=${lag_bytes} last_msg_age_s=${msg_age} newest_log=${newest} (UTC)"

if [ "${enabled:-0}" != "1" ]; then
  echo "replica-health: subscription is disabled or missing" >&2
  exit 2
fi
[ "${pending:-999}" = "0" ] || { echo "replica-health: initial copy still running (${pending} table(s))" >&2; exit 1; }
exit 0
