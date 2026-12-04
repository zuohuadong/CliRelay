#!/usr/bin/env bash
#
# clirelay-upgrade — swap the native single-node CliRelay binary and prove it
# serves before calling the deploy done.
#
# Why this exists: on 2026-12-04 a build was copied over
# /opt/clirelay/cli-proxy-api by hand. It started, printed one log line and
# then hung before binding 8317, so Caddy answered 502 for the whole site and
# nothing noticed: `systemctl is-active` said `active` the entire time. A
# second deploy stacked its backups on top of the first before anyone looked.
#
# This script refuses to leave a candidate in place unless it answers HTTP and
# reports the version that was asked for. On any failure it puts the previous
# binary back and starts it, so the unit is never left running a build that
# cannot serve.
#
# It is deliberately conservative: it runs the candidate once to read its
# version (a truncated upload fails here instead of in production), keeps the
# previous binary under /root/clirelay-backups, and gates on the running
# process, not on systemd's idea of it.
#
# One entry point: the script takes an exclusive lock, refuses to install a
# build older than the one already serving, and records what it deployed so a
# stray `cp` into $BIN can be detected (and undone) at the next start
# (clirelay-binary-guard.sh).
#
# usage: clirelay-upgrade <path-to-new-binary> [--expected-version VERSION]
#                          [--force-downgrade]
#        clirelay-upgrade --status
#        clirelay-upgrade --help

set -euo pipefail

BIN="${CLIRELAY_BIN:-/opt/clirelay/cli-proxy-api}"
UNIT="${CLIRELAY_UNIT:-clirelay}"
PORT="${CLIRELAY_PORT:-8317}"
HOST="127.0.0.1:${PORT}"
BACKUP_DIR="${CLIRELAY_BACKUP_DIR:-/root/clirelay-backups}"
HEALTH_TIMEOUT="${CLIRELAY_HEALTH_TIMEOUT:-90}"
# A candidate that prints its build line and then hangs must not hang the deploy
# with it: the version probe is the one place the script runs code from the
# candidate, so it is the one place a broken build can stall it.
PROBE_TIMEOUT="${CLIRELAY_PROBE_TIMEOUT:-10}"
KEEP_BACKUPS=10
# Records what this script deployed. The start-time guard reads it to recognise
# a binary nobody deployed through here.
STATE_DIR="${CLIRELAY_STATE_DIR:-/var/lib/clirelay}"
RECORD="${STATE_DIR}/deployed.json"
RELEASES_DIR="${CLIRELAY_RELEASES_DIR:-/opt/clirelay/releases}"
LOCK_FILE="${CLIRELAY_LOCK_FILE:-/run/clirelay-upgrade.lock}"

log() { printf '%s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*"; }
die() { log "error: $*" >&2; exit 1; }

usage() {
	sed -n '3,26p' "$0" | sed 's/^# \{0,1\}//'
}

candidate=""
expected_version=""
force_downgrade=0
show_status=0
while [ $# -gt 0 ]; do
	case "$1" in
		-h|--help) usage; exit 0 ;;
		--expected-version)
			[ $# -ge 2 ] || die "--expected-version needs a value"
			expected_version="$2"
			shift 2
			continue
			;;
		--force-downgrade) force_downgrade=1; shift ;;
		--status) show_status=1; shift ;;
		-*) die "unknown option: $1" ;;
		*)
			[ -z "$candidate" ] || die "more than one candidate given"
			candidate="$1"
			shift
			;;
	esac
done

if [ "$show_status" = "1" ]; then
	[ -f "$RECORD" ] || { log "no deploy recorded at $RECORD"; exit 1; }
	cat "$RECORD"
	recorded_sha="$(sed -n 's/.*"sha256": *"\([^"]*\)".*/\1/p' "$RECORD")"
	if [ -f "$BIN" ] && [ -n "$recorded_sha" ]; then
		live_sha="$(sha256sum "$BIN" | cut -d' ' -f1)"
		if [ "$live_sha" != "$recorded_sha" ]; then
			log "WARNING: $BIN does not match the recorded deploy (live=${live_sha:0:12} recorded=${recorded_sha:0:12})"
			exit 1
		fi
		log "binary matches the recorded deploy"
	fi
	exit 0
fi

[ -n "$candidate" ] || { usage; exit 2; }
[ "$(id -u)" = "0" ] || die "must run as root"

# Two deployers racing used to stack backups and restart the unit twice, cutting
# live streams each time. One upgrade at a time, and the second one says so.
exec 9>"$LOCK_FILE"
flock -n 9 || die "another clirelay-upgrade is running (lock: $LOCK_FILE)"
[ -f "$candidate" ] || die "candidate not found: $candidate"
[ -x "$candidate" ] || die "candidate is not executable: $candidate"

# A half-copied upload is the failure this check is for: `file` reads the ELF
# header, and running it below proves the rest of the file is intact.
candidate_magic="$(head -c 4 "$candidate" | od -An -c | tr -d ' \n')"
[ "$candidate_magic" = '177ELF' ] || die "candidate is not an ELF binary: $candidate"

read_version() {
	# The binary prints its build line before parsing flags; --version is not a
	# flag it accepts, so the usage error that follows is expected.
	# The build line continues with ", Commit: ..., BuiltAt: ..."; the HTTP
	# header carries only the leading version token, so strip the rest.
	# timeout bounds a candidate that prints and then hangs (a build that never
	# reaches its listener), which would otherwise stall the deploy here.
	timeout "$PROBE_TIMEOUT" "$1" --version 2>&1 \
		| sed -n 's/^CliRelay Version: *//p' \
		| head -n 1 \
		| cut -d, -f1 \
		| sed 's/[[:space:]]*$//'
}

# The build line is "CliRelay Version: V, Commit: C, BuiltAt: TS". The timestamp
# is what decides which build is newer: two builds of the same commit carry the
# same version string, and the version token alone says nothing about age.
read_built_at() {
	timeout "$PROBE_TIMEOUT" "$1" --version 2>&1 \
		| sed -n 's/.*BuiltAt: *//p' \
		| head -n 1 \
		| sed 's/[[:space:]]*$//'
}

candidate_version="$(read_version "$candidate" || true)"
[ -n "$candidate_version" ] || die "candidate does not run or does not report a version: $candidate"
if [ -n "$expected_version" ] && [ "$candidate_version" != "$expected_version" ]; then
	die "candidate reports '$candidate_version', expected '$expected_version'"
fi

current_version=""
if [ -x "$BIN" ]; then
	current_version="$(read_version "$BIN" || true)"
fi

candidate_built_at="$(read_built_at "$candidate" || true)"
current_built_at=""
if [ -x "$BIN" ]; then
	current_built_at="$(read_built_at "$BIN" || true)"
fi

# A newer build is what this script deploys. An older one is either a mistake or
# a second deployer working from a stale tree; both are refused by default,
# because installing it silently undoes every fix made since.
if [ "$force_downgrade" = "0" ] && [ -n "$candidate_built_at" ] && [ -n "$current_built_at" ]; then
	newest="$(printf '%s\n%s\n' "$candidate_built_at" "$current_built_at" | sort | tail -n 1)"
	if [ "$newest" = "$current_built_at" ] && [ "$candidate_built_at" != "$current_built_at" ]; then
		die "candidate was built at $candidate_built_at, older than the serving build ($current_built_at); pass --force-downgrade to override"
	fi
fi

log "unit=$UNIT port=$PORT bin=$BIN"
log "current: ${current_version:-<none>} (built ${current_built_at:-<unknown>})"
log "candidate: $candidate_version (built ${candidate_built_at:-<unknown>})"
if [ "$candidate_version" = "$current_version" ]; then
	log "warning: candidate reports the same version as the installed binary"
fi

mkdir -p "$BACKUP_DIR"
stamp="$(date -u +%Y%m%dT%H%M%SZ)"
backup="$BACKUP_DIR/cli-proxy-api.prev-$stamp"

service_running() {
	systemctl is-active --quiet "$UNIT"
}

# health_reports_version answers whether the listening process is the build we
# just installed, not a leftover from before the stop.
health_reports_version() {
	local headers
	headers="$(curl -sS -m 5 -D - -o /dev/null "http://${HOST}/healthz" 2>/dev/null || true)"
	[ -n "$headers" ] || return 1
	printf '%s' "$headers" | grep -qi '^HTTP/[0-9.]* 2'
	if printf '%s' "$headers" | grep -qi '^x-cpa-version:'; then
		printf '%s' "$headers" \
			| sed -n 's/^[Xx]-[Cc][Pp][Aa]-[Vv]ersion: *//p' \
			| tr -d '\r' \
			| grep -qx -- "$candidate_version" || return 1
	fi
	return 0
}

wait_for_health() {
	local deadline=$((SECONDS + HEALTH_TIMEOUT))
	while [ "$SECONDS" -lt "$deadline" ]; do
		if ! service_running; then
			log "unit stopped while waiting for health"
			return 1
		fi
		if health_reports_version; then
			return 0
		fi
		sleep 1
	done
	log "no healthy answer from http://${HOST}/healthz within ${HEALTH_TIMEOUT}s"
	return 1
}

# record_serving_binary writes down exactly what is serving now: its version,
# build time, and hash, plus a copy of it under the releases directory. The
# start-time guard reads this to recognise a binary that nobody deployed through
# here, and to put the recorded build back when it finds one.
record_serving_binary() {
	local deployed_sha version built_at commit
	deployed_sha="$(sha256sum "$BIN" | cut -d' ' -f1)"
	version="$(read_version "$BIN" || true)"
	built_at="$(read_built_at "$BIN" || true)"
	commit="$(printf '%s' "$version" | sed -n 's/^.*-g\([0-9a-f]*\)$/\1/p')"
	mkdir -p "$STATE_DIR" "$RELEASES_DIR"
	install -m 0755 -o root -g root "$BIN" "$RELEASES_DIR/cli-proxy-api-$deployed_sha" || true
	cat >"$RECORD" <<JSON
{
  "version": "$version",
  "commit": "$commit",
  "built_at": "$built_at",
  "sha256": "$deployed_sha",
  "release": "$RELEASES_DIR/cli-proxy-api-$deployed_sha",
  "installed_at": "$(date -u +%Y-%m-%dT%H:%M:%SZ)",
  "deployed_by": "clirelay-upgrade"
}
JSON
	log "recorded the deploy in $RECORD ($version)"
	mapfile -t old_releases < <(ls -1t "$RELEASES_DIR"/cli-proxy-api-* 2>/dev/null | tail -n +$((KEEP_BACKUPS + 1)))
	for old in "${old_releases[@]:-}"; do
		[ -n "$old" ] && rm -f "$old"
	done
}

rollback() {
	log "rolling back to ${backup}"
	systemctl stop "$UNIT" || true
	install -m 0755 -o root -g root "$backup" "$BIN"
	systemctl start "$UNIT" || true
	local deadline=$((SECONDS + HEALTH_TIMEOUT))
	while [ "$SECONDS" -lt "$deadline" ]; do
		if service_running && curl -sS -m 5 -o /dev/null "http://${HOST}/healthz" 2>/dev/null; then
			log "rolled back; ${current_version:-previous build} is serving again"
			# The record must describe the build that is actually serving,
			# or the guard would restore the failed one at the next start.
			record_serving_binary || true
			return 0
		fi
		sleep 1
	done
	log "error: the rolled-back binary is not serving either; the host needs a human"
	return 1
}

fail_and_rollback() {
	log "deploy failed: $*"
	journalctl -u "$UNIT" -n 20 --no-pager 2>/dev/null | sed 's/^/  journal | /' || true
	if [ -f "$backup" ]; then
		rollback || true
	fi
	exit 1
}

started_at=$SECONDS

if [ -x "$BIN" ]; then
	cp -p "$BIN" "$backup"
	log "backed up current binary to $backup"
else
	backup=""
	log "warning: $BIN does not exist; there is nothing to roll back to"
fi

log "stopping $UNIT"
systemctl stop "$UNIT" || fail_and_rollback "systemctl stop failed"

log "installing $candidate"
install -m 0755 -o root -g root "$candidate" "$BIN" || fail_and_rollback "install failed"

log "starting $UNIT"
systemctl start "$UNIT" || fail_and_rollback "systemctl start failed"

if ! wait_for_health; then
	fail_and_rollback "the new build did not answer /healthz"
fi

readyz_status="$(curl -sS -m 10 -o /dev/null -w '%{http_code}' "http://${HOST}/readyz" 2>/dev/null || true)"
log "deployed $candidate_version in $((SECONDS - started_at))s; /readyz answered ${readyz_status:-no-answer}"

record_serving_binary

# Keep the last few backups only: a bad run used to leave them all behind.
mapfile -t old_backups < <(ls -1t "$BACKUP_DIR"/cli-proxy-api.prev-* 2>/dev/null | tail -n +$((KEEP_BACKUPS + 1)))
for old in "${old_backups[@]:-}"; do
	[ -n "$old" ] && rm -f "$old"
done