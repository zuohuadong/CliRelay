#!/usr/bin/env bash
#
# clirelay-binary-guard-test — the guard's contract, without systemd or root.
#
# Run it from anywhere: bash deploy/single-node/clirelay-binary-guard-test.sh
#
# It builds the same situation the host hit: a build recorded by
# clirelay-upgrade, and something else writing over the binary path.

set -uo pipefail

GUARD="$(cd "$(dirname "$0")" && pwd)/clirelay-binary-guard.sh"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

failures=0
pass() { printf 'ok   %s\n' "$*"; }
fail() { printf 'FAIL %s\n' "$*"; failures=$((failures + 1)); }

# fake_binary writes a stand-in for the real build: the guard only reads its
# version line, and a plain script proves the guard does not need the ELF.
fake_binary() {
	local path="$1" version="$2"
	cat >"$path" <<EOF
#!/bin/sh
echo "CliRelay Version: $version, Commit: deadbeef, BuiltAt: 2026-12-04T07:00:00Z"
EOF
	chmod 0755 "$path"
}

setup() {
	bin="$work/cli-proxy-api"
	state="$work/state"
	mkdir -p "$state" "$work/releases"
	fake_binary "$bin" "v1-recorded"
	sha="$(sha256sum "$bin" | cut -d' ' -f1)"
	install -m 0755 "$bin" "$work/releases/cli-proxy-api-$sha"
	cat >"$state/deployed.json" <<JSON
{
  "version": "v1-recorded",
  "commit": "deadbeef",
  "built_at": "2026-12-04T07:00:00Z",
  "sha256": "$sha",
  "release": "$work/releases/cli-proxy-api-$sha",
  "installed_at": "2026-12-04T07:01:00Z",
  "deployed_by": "clirelay-upgrade"
}
JSON
}

run_guard() {
	CLIRELAY_BIN="$bin" \
	CLIRELAY_STATE_DIR="$state" \
	CLIRELAY_OVERRIDE="$work/allow-unverified-binary" \
		bash "$GUARD" "$@"
}

# version_of reads the marker the fake binary prints; the guard reads the same
# line by running it.
version_of() {
	sed -n 's/^echo "CliRelay Version: *//p' "$bin" | head -n 1 | cut -d, -f1
}

# 1. A binary nobody deployed is replaced by the recorded one.
setup
fake_binary "$bin" "v0-foreign"
if run_guard >"$work/out1" 2>&1; then
	if [ "$(version_of)" = "v1-recorded" ]; then
		pass "a foreign binary is replaced by the recorded build"
	else
		fail "a foreign binary survived: $(version_of)"
	fi
else
	fail "the guard failed on a foreign binary: $(cat "$work/out1")"
fi

# 2. The recorded binary is left alone (and silent).
setup
if run_guard >"$work/out2" 2>&1 && [ ! -s "$work/out2" ]; then
	pass "a matching binary is untouched and quiet"
else
	fail "a matching binary triggered the guard: $(cat "$work/out2")"
fi

# 3. The override keeps the foreign binary in place.
setup
fake_binary "$bin" "v0-foreign"
touch "$work/allow-unverified-binary"
run_guard >"$work/out3" 2>&1
if [ "$(version_of)" = "v0-foreign" ]; then
	pass "the override lets a hand-placed binary run"
else
	fail "the override was ignored"
fi
rm -f "$work/allow-unverified-binary"

# 4. A missing release copy leaves the binary alone instead of guessing.
setup
rm -f "$work"/releases/*
fake_binary "$bin" "v0-foreign"
run_guard >"$work/out4" 2>&1
if [ "$(version_of)" = "v0-foreign" ] && grep -q "release copy is missing" "$work/out4"; then
	pass "no release copy: the binary is left alone and the reason is logged"
else
	fail "a missing release copy changed the binary or said nothing: $(cat "$work/out4")"
fi

# 5. --check reports the mismatch and changes nothing.
setup
fake_binary "$bin" "v0-foreign"
if run_guard --check >"$work/out5" 2>&1; then
	fail "--check did not report a mismatch"
elif [ "$(version_of)" = "v0-foreign" ]; then
	pass "--check reports a mismatch without touching the binary"
else
	fail "--check changed the binary"
fi

# 6. A release copy that no longer matches its hash is not restored.
setup
fake_binary "$work/releases/cli-proxy-api-$(sha256sum "$bin" | cut -d' ' -f1)" "v1-recorded"
fake_binary "$bin" "v0-foreign"
for f in "$work"/releases/*; do printf '#!/bin/sh\necho tampered\n' >"$f"; done
run_guard >"$work/out6" 2>&1
if [ "$(version_of)" = "v0-foreign" ] && grep -q "does not match its own hash" "$work/out6"; then
	pass "a tampered release copy is refused"
else
	fail "a tampered release copy was installed: $(cat "$work/out6")"
fi

# 8. clirelay-upgrade holds its lock until health passes and the record is
# rewritten. The candidate must survive that start; otherwise the health gate
# sees the previous build and rolls the deploy back.
if command -v flock >/dev/null 2>&1; then
	setup
	fake_binary "$bin" "v2-candidate"
	lock="$work/upgrade.lock"
	: >"$lock"
	exec 9>"$lock"
	if flock -n 9; then
		export CLIRELAY_LOCK_FILE="$lock"
		run_guard >"$work/out8" 2>&1
		status=$?
		unset CLIRELAY_LOCK_FILE
		flock -u 9
		if [ "$status" -eq 0 ] && [ "$(version_of)" = "v2-candidate" ] && grep -q "holds the lock" "$work/out8"; then
			pass "an in-progress upgrade is not reverted"
		else
			fail "an in-progress upgrade was reverted: $(version_of) $(cat "$work/out8")"
		fi
	else
		fail "could not take the test lock"
	fi
else
	printf 'skip an in-progress upgrade is not reverted (flock is not installed)\n'
fi

# 7. No record at all: the guard stays out of the way.
rm -f "$state/deployed.json"
fake_binary "$bin" "v0-foreign"
run_guard >"$work/out7" 2>&1
if [ "$(version_of)" = "v0-foreign" ] && grep -q "no deploy recorded" "$work/out7"; then
	pass "an unrecorded host is left as it is"
else
	fail "the guard acted without a record: $(cat "$work/out7")"
fi

if [ "$failures" -ne 0 ]; then
	printf '\n%d check(s) failed\n' "$failures"
	exit 1
fi
printf '\nall checks passed\n'