#!/usr/bin/env bash
#
# clirelay-binary-guard — make clirelay-upgrade the only way to change the
# serving binary.
#
# Why this exists: on 2026-12-04 two deployers worked the same host. One copied
# a build of an older commit over /opt/clirelay/cli-proxy-api and restarted the
# unit; the stream fixes that had been deployed an hour earlier were gone, live
# SSE streams were cut several times in four minutes, and nothing in the logs
# said which deploy won. Restoring the right build by hand only holds until the
# next `cp`.
#
# This runs as ExecStartPre, before the process that would serve traffic. It
# compares the binary on disk with the one clirelay-upgrade recorded, and when
# they differ it puts the recorded build back. A start therefore either serves
# the build that was deployed and verified, or the deploy that replaced it
# announced itself through clirelay-upgrade.
#
# The one exception is clirelay-upgrade itself. It installs the candidate and
# only writes the deploy record after /healthz reports that version, while
# still holding /run/clirelay-upgrade.lock. Restoring during that window puts
# the previous build back and makes the health gate roll the deploy back.
#
# Deliberately conservative: an unreadable record, a missing release copy, or a
# record that does not hash-match its own release leaves the binary alone. The
# guard never blocks a start; the worst case is the old behaviour.
#
# Escape hatch: `touch /etc/clirelay/allow-unverified-binary` (or run with
# CLIRELAY_ALLOW_UNVERIFIED_BINARY=1) skips the check, for a host where the
# recorded build is the broken one.
#
# usage: clirelay-binary-guard            (systemd ExecStartPre)
#        clirelay-binary-guard --check    (report only, exit 1 on a mismatch)

set -uo pipefail

BIN="${CLIRELAY_BIN:-/opt/clirelay/cli-proxy-api}"
STATE_DIR="${CLIRELAY_STATE_DIR:-/var/lib/clirelay}"
RECORD="${STATE_DIR}/deployed.json"
OVERRIDE="${CLIRELAY_OVERRIDE:-/etc/clirelay/allow-unverified-binary}"

mode="apply"
case "${1:-}" in
	--check) mode="check" ;;
	-h|--help) sed -n '3,29p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
	"") ;;
	*) echo "clirelay-binary-guard: unknown option: $1" >&2; exit 2 ;;
esac

say() { printf 'clirelay-binary-guard: %s\n' "$*"; }

# upgrade_holds_lock is true only while clirelay-upgrade is inside its critical
# section. The record still names the previous build until health passes, so
# this start must keep the candidate the upgrade just installed.
upgrade_holds_lock() {
	local lock="${CLIRELAY_LOCK_FILE:-/run/clirelay-upgrade.lock}"
	[ -e "$lock" ] || return 1
	command -v flock >/dev/null 2>&1 || return 1
	exec 8>>"$lock" || return 1
	if flock -n 8; then
		flock -u 8
		return 1
	fi
	return 0
}

if [ "${CLIRELAY_ALLOW_UNVERIFIED_BINARY:-0}" = "1" ] || [ -e "$OVERRIDE" ]; then
	say "override in place; not checking $BIN"
	exit 0
fi

[ -f "$RECORD" ] || { say "no deploy recorded at $RECORD; nothing to compare"; exit 0; }
[ -f "$BIN" ] || { say "no binary at $BIN; nothing to compare"; exit 0; }

recorded_sha="$(sed -n 's/.*"sha256": *"\([^"]*\)".*/\1/p' "$RECORD" | head -n 1)"
release_path="$(sed -n 's/.*"release": *"\([^"]*\)".*/\1/p' "$RECORD" | head -n 1)"
recorded_version="$(sed -n 's/.*"version": *"\([^"]*\)".*/\1/p' "$RECORD" | head -n 1)"

[ -n "$recorded_sha" ] || { say "the record carries no hash; not checking"; exit 0; }

live_sha="$(sha256sum "$BIN" 2>/dev/null | cut -d' ' -f1)"
if [ "$live_sha" = "$recorded_sha" ]; then
	exit 0
fi

live_version="$("$BIN" --version 2>/dev/null | sed -n 's/^CliRelay Version: *//p' | head -n 1 | cut -d, -f1 || true)"
say "MISMATCH: $BIN is ${live_version:-<unreadable>} (${live_sha:0:12}), recorded deploy is ${recorded_version:-<unknown>} (${recorded_sha:0:12})"

if upgrade_holds_lock; then
	say "clirelay-upgrade holds the lock; leaving its candidate in place"
	exit 0
fi

if [ "$mode" = "check" ]; then
	say "a binary that was not deployed by clirelay-upgrade is in place"
	exit 1
fi

if [ -z "$release_path" ] || [ ! -f "$release_path" ]; then
	say "the recorded release copy is missing ($release_path); leaving $BIN alone"
	exit 0
fi

release_sha="$(sha256sum "$release_path" 2>/dev/null | cut -d' ' -f1)"
if [ "$release_sha" != "$recorded_sha" ]; then
	say "the recorded release copy does not match its own hash; leaving $BIN alone"
	exit 0
fi

say "restoring the recorded build ${recorded_version:-$recorded_sha} over $BIN"
# root:root is the ownership the deploy leaves behind; outside root (a test run,
# a dev box) plain install is the same thing minus the ownership.
restore() {
	if [ "$(id -u)" = "0" ]; then
		install -m 0755 -o root -g root "$release_path" "$BIN"
	else
		install -m 0755 "$release_path" "$BIN"
	fi
}
if restore; then
	say "restored; the deploy that replaced it did not go through clirelay-upgrade"
	exit 0
fi

say "could not restore $BIN; starting whatever is there"
exit 0