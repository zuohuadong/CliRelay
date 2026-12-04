# deploy/single-node

Host-side pieces of a single-node CliRelay deployment: one application host
running the native blue-green slots (`clirelay2-8318` / `clirelay2-8319`,
switched by `scripts/deploy-blue-green.sh`) and PostgreSQL in the
`clirelay-pg` container. hk-155 runs this layout since 2026-10-18.

These files are root-managed, like the deploy scripts: GitHub Actions never
uploads them. After a change is merged, root copies them to the host.

| File | Installed as | What it does |
|---|---|---|
| `clirelay-watchdog.sh` | `/usr/local/bin/clirelay-watchdog.sh` | SIGKILLs the active slot once it has stopped answering HTTP, so `Restart=always` replaces a hung process. A slow slot (one that still answers, even with 503) is left alone. Watches only the slot `/opt/clirelay2/.active-port` names, skips a slot within 180 s of starting, and never starts a unit |
| `clirelay-watchdog.service` | `/etc/systemd/system/clirelay-watchdog.service` | Runs the watchdog; logs go to `journalctl -u clirelay-watchdog` |
| `clirelay-native-upgrade.sh` | `/usr/local/bin/clirelay-upgrade` | Replaces the binary of a **single-slot** native unit (`clirelay` on `127.0.0.1:8317`), gated on the new process answering `/healthz` with the version it was asked for, with automatic rollback to the previous binary. Takes an exclusive lock, refuses to install a build older than the one serving, and records what it deployed |
| `clirelay-binary-guard.sh` | `/usr/local/bin/clirelay-binary-guard` | Runs as `ExecStartPre`: if `/opt/clirelay/cli-proxy-api` is not the binary `clirelay-upgrade` recorded, it puts the recorded build back, so a hand-placed `cp` cannot silently replace a deployed build |
| `clirelay-guard.conf` | `/etc/systemd/system/clirelay.service.d/guard.conf` | Installs the guard as `ExecStartPre`, non-blocking (`-` prefix: it never stops a start) |
| `clirelay-binary-guard-test.sh` | — | The guard's contract, runnable anywhere: `bash deploy/single-node/clirelay-binary-guard-test.sh` |

### Why the upgrade script exists

On 2026-12-04 a build was copied over `/opt/clirelay/cli-proxy-api` by hand. It
started, logged one line and then hung before binding 8317: Caddy answered 502
for the whole site while `systemctl is-active` kept saying `active`, and a
second deploy stacked its backups on the first one before anyone looked at the
process.

`clirelay-upgrade` runs the candidate once to read its version (a truncated
upload fails there), keeps the previous binary under `/root/clirelay-backups`,
stops the unit, installs, starts, and only then reports success — after
`/healthz` answers 2xx with `x-cpa-version` equal to the candidate's version.
Anything short of that puts the previous binary back and starts it again:

```bash
install -m 0755 clirelay-native-upgrade.sh /usr/local/bin/clirelay-upgrade
clirelay-upgrade /root/cli-proxy-api.new --expected-version v0.6.5-7471-g64c35950f
```

The rollback branch is exercised, not assumed. An isolated unit
(`clirelay-selftest`, `127.0.0.1:18317`, a stand-in binary) was given a
candidate that prints its build line and then never listens: the health gate
failed, the previous binary came back and served again. That drill is also how
the `CLIRELAY_PROBE_TIMEOUT` bound in `read_version` was found — the same
candidate otherwise blocks the version probe forever.

### One entry point

On 2026-12-04 two deployers worked the same host: one of them copied a build of
an older commit over `/opt/clirelay/cli-proxy-api` and restarted the unit three
times in four minutes. The stream fixes deployed an hour earlier were gone from
the running process, live SSE streams were cut repeatedly (clients show that as
an answer that stops, resumes and leaves a gap), and nothing in the log said
which deploy had won.

Three things now hold the entry point:

* **Lock** — `clirelay-upgrade` takes `flock -n` on `/run/clirelay-upgrade.lock`;
  a second upgrade exits with `another clirelay-upgrade is running` instead of
  interleaving backups and restarts.
* **No silent downgrade** — the build line carries `BuiltAt`. A candidate older
  than the binary already serving is refused (`--force-downgrade` overrides), so
  working from a stale tree cannot undo a deploy.
* **Start-time guard** — after a successful deploy the script writes
  `/var/lib/clirelay/deployed.json` (version, commit, `BuiltAt`, sha256, release
  copy under `/opt/clirelay/releases/`). The guard compares that hash with the
  binary on disk at every start and restores the recorded build when they
  differ. It never blocks a start: an unreadable record, a missing release copy
  or a release copy that does not match its own hash all leave the binary alone
  and log why. `/etc/clirelay/allow-unverified-binary` skips the check for the
  case where the recorded build is the broken one.

`clirelay-upgrade --status` prints the record and fails when the binary on disk
no longer matches it:

```bash
clirelay-upgrade --status
```

### The stop window on a single slot

There is no second slot to move traffic to, so a restart is downtime for as
long as the old process drains plus the new one's startup. `TimeoutStopSec`
has to outlive the binary's `CLIRELAY_SHUTDOWN_GRACE`, which defaults to 300 s;
a unit left at `TimeoutStopSec=90` is therefore SIGKILLed mid-drain on any open
stream and loses the usage flush. The single-slot hosts set
`CLIRELAY_SHUTDOWN_GRACE=20s` (in `/etc/clirelay/clirelay.env`) and
`TimeoutStopSec=110` (a drop-in: grace + the 90 s headroom that
`scripts/deploy-blue-green.sh` derives), which bounds the drain without cutting
it out of the shutdown.

What the watchdog counts, every `WATCHDOG_INTERVAL` (30 s):

| The slot | Counted as | Action |
|---|---|---|
| answers `/readyz` with any HTTP status (204, or 503 `postgres` / `draining`, ...) | alive | count cleared; a non-2xx answer is logged with its reason |
| sends nothing on `/readyz` within 8 s, but answers `/healthz` within 15 s | slow | count cleared, logged |
| answers neither: timeout, or the connection closed or reset without a reply | hung | SIGKILL after `WATCHDOG_FAILS` (4) such rounds in a row |
| refuses the connection, after answering at least once since it started | not listening (a drain after a SIGTERM that did not come from systemd, or a process that closed its listener) | SIGKILL after `WATCHDOG_REFUSED_FAILS` (20) rounds in a row, about 10 min, past the 300 s shutdown grace plus 90 s of shutdown work |
| refuses the connection and has not answered since it started | still starting | left alone, logged once |
| is not `active`/`running` (crashed, stopping, stopped) or started under 180 s ago | | left alone |

Before each SIGKILL it writes the slot's memory, CPU and process state to
`/var/log/clirelay-watchdog/hang-<time>-<port>.txt`.

Install or update the watchdog:

```bash
install -m 0755 clirelay-watchdog.sh /usr/local/bin/clirelay-watchdog.sh
install -m 0644 clirelay-watchdog.service /etc/systemd/system/clirelay-watchdog.service
systemctl daemon-reload && systemctl enable --now clirelay-watchdog && systemctl restart clirelay-watchdog
```

Why it is shaped this way: the first watchdog on hk-155 had port 8319
hard-coded. On 2026-10-27 the deploy moved traffic to 8318 and the drain
stopped 8319; the watchdog read the closed listener as a hang, SIGKILLed the
draining process (cutting its shutdown grace) and started it again, leaving
the retired build running next to the new one. `scripts/gha-node-verify.sh`
now looks at the old slot again 90 s after it stopped and fails the rollout
if anything brought it back.

On 2026-11-16 the next version counted any non-2xx `/readyz` as a failure.
A slot pinned on CPU by a quadratic request translation (fixed in #1301)
answered 503 `postgres` to four probes in a row, because its 2 s PostgreSQL
ping timed out; the watchdog SIGKILLed it at 17:06, cutting every request in
flight, and the clients' retries kept the new process busier still. Its
snapshot showed a sleeping process with 206 established connections and no
memory pressure. `/readyz` says whether the slot should get traffic, not
whether it is alive, so the watchdog now only kills a slot that sends no
HTTP answer at all.

## Backups

The database backups use the scripts in `../cluster/backup` with
`PG_CONTAINER=clirelay-pg` in `/etc/clirelay-cluster/backup.env`; the design
and the measurements are in
[docs/multi-instance-deployment.md](../../docs/multi-instance-deployment.md),
section 4.8 "Single node".

On the database host:

```bash
# /etc/clirelay-cluster/backup.env (root, 0600)
PG_CONTAINER=clirelay-pg
PG_SUPERUSER=cliproxy
BACKUP_DIR=/opt/clirelay-cluster/backups
KEEP=7
MAX_RATE=20M
```

```bash
docker exec clirelay-pg psql -U cliproxy -d postgres -c "ALTER SYSTEM SET max_slot_wal_keep_size = '4GB'" -c "SELECT pg_reload_conf()"
install -d /opt/clirelay-cluster/backup
install -m 0644 ../cluster/backup/backup-lib.sh /opt/clirelay-cluster/backup/
install -m 0755 ../cluster/backup/{pg-basebackup,pg-receivewal,pitr-drill}.sh /opt/clirelay-cluster/backup/
install -m 0644 ../cluster/backup/clirelay-pg-{receivewal.service,basebackup.service,basebackup.timer} /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now clirelay-pg-receivewal clirelay-pg-basebackup.timer
```

On the offsite host (another provider, another region), the pull key is
generated there and authorized on the database host as
`from="<offsite IP>",restrict,command="/usr/bin/rrsync -ro /opt/clirelay-cluster/backups" ssh-ed25519 ...`:

```bash
# /etc/clirelay-cluster/backup.env (root, 0600)
PULL_SOURCE=root@<database host>
PULL_PORT=<ssh port>
PULL_KEY=/root/.ssh/clirelay_backup_pull
PULL_KNOWN_HOSTS=/etc/clirelay-cluster/pull_known_hosts
BACKUP_DIR=/opt/clirelay-cluster/backups
KEEP=14
MAX_LAG_SECONDS=1800
DRILL_MEMORY=768m
```

```bash
install -d /opt/clirelay-cluster/backup /etc/systemd/system/clirelay-pitr-drill.service.d
install -m 0644 ../cluster/backup/backup-lib.sh /opt/clirelay-cluster/backup/
install -m 0755 ../cluster/backup/{offsite-pull,pitr-drill}.sh /opt/clirelay-cluster/backup/
install -m 0644 ../cluster/backup/clirelay-offsite-pull.{service,timer} ../cluster/backup/clirelay-pitr-drill.{service,timer} /etc/systemd/system/
install -m 0644 ../cluster/backup/clirelay-pitr-drill.offsite.conf /etc/systemd/system/clirelay-pitr-drill.service.d/offsite.conf
systemctl daemon-reload
systemctl enable --now clirelay-offsite-pull.timer clirelay-pitr-drill.timer
systemctl start clirelay-pitr-drill   # first drill: pull, restore, replay
```

### Where a restart is still visible

Two windows remain, both bounded and both measured on the hk-155 host
(2026-12-04 15:14):

| Window | Length | Cause |
|---|---|---|
| drain | up to `CLIRELAY_SHUTDOWN_GRACE` (20 s here) | in-flight streams are given time to finish; the ones still open at the deadline are closed, and that is now logged as `shutdown grace expired with N in-flight request(s); closing them` instead of an error |
| startup | ~18 s | the pre-listener database work (connect, usage snapshot, request-log body purge) runs before the listener binds |

A deploy therefore shows ~40 s of 502 at the edge. Removing it needs the old
process to keep serving until the new one listens on the same port
(`SO_REUSEPORT`), which is not implemented: the honest options today are
deploying less often, or accepting the window.
