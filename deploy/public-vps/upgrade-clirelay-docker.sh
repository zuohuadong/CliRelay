#!/usr/bin/env bash
# Upgrade a Docker-deployed CliRelay node from a locally built binary.
#
# The server never compiles anything: the binary is cross-compiled here and then
# baked into an image layered on top of the image the node is already running, so
# only the ~65 MB executable changes. That keeps an upgrade reversible (the old
# image tag stays on the host) and avoids a pull-based updater that a
# `pull_policy: never` node cannot satisfy.
#
#   ./upgrade-clirelay-docker.sh --host 101.33.66.165 --domain https://cliapi.029110.xyz
#
# Rollback: set CLI_PROXY_IMAGE in /opt/clirelay/.env back to the tag printed at
# the end of a successful run and `docker compose up -d --force-recreate`.
set -euo pipefail

HOST=""
DOMAIN=""
PROJECT_DIR="/opt/clirelay"
SSH_OPTS=(-4 -o IPQoS=none -o Compression=no)
DRY_RUN=0
while [ $# -gt 0 ]; do
  case "$1" in
    --host) HOST="$2"; shift 2;;
    --host=*) HOST="${1#*=}"; shift;;
    --domain) DOMAIN="$2"; shift 2;;
    --domain=*) DOMAIN="${1#*=}"; shift;;
    --project-dir) PROJECT_DIR="$2"; shift 2;;
    --dry-run) DRY_RUN=1; shift;;
    -h|--help) sed -n '2,14p' "$0"; exit 0;;
    *) echo "unknown argument: $1" >&2; exit 2;;
  esac
done
[ -n "$HOST" ] || { echo "--host is required" >&2; exit 2; }
[ -n "$DOMAIN" ] || { echo "--domain is required (used for the post-upgrade check)" >&2; exit 2; }

REPO_ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
cd "$REPO_ROOT"

SHA=$(git rev-parse --short=9 HEAD)
COMMIT=$(git rev-parse HEAD)
if ! git diff --quiet || ! git diff --cached --quiet; then
  echo "refusing to deploy a dirty tree: commit or stash first" >&2
  exit 1
fi
BUILD_DATE=$(date -u +%Y-%m-%dT%H:%M:%SZ)
VERSION="v0.6.5-$(git rev-list --count HEAD)-g${SHA}"
TAG="clirelay:${SHA}-$(date -u +%Y%m%d%H%M%S)"

BIN=/tmp/clirelay-build/cli-proxy-api-${SHA}
mkdir -p /tmp/clirelay-build
echo "== build ${VERSION} (${SHA})"
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
  -ldflags="-s -w -X github.com/router-for-me/CLIProxyAPI/v6/internal/buildinfo.Version=${VERSION} -X github.com/router-for-me/CLIProxyAPI/v6/internal/buildinfo.Commit=${SHA} -X github.com/router-for-me/CLIProxyAPI/v6/internal/buildinfo.BuildDate=${BUILD_DATE}" \
  -o "$BIN" ./cmd/server/
ls -l "$BIN"

if [ "$DRY_RUN" = "1" ]; then
  echo "== dry run: would deploy ${TAG} to ${HOST}${PROJECT_DIR} and verify ${DOMAIN}"
  exit 0
fi

echo "== upload"
scp "${SSH_OPTS[@]}" "$BIN" "root@${HOST}:/root/CLIProxyAPI.${SHA}"

echo "== assemble image and switch"
ssh "${SSH_OPTS[@]}" "root@${HOST}" bash -s -- "$SHA" "$TAG" "$PROJECT_DIR" "$DOMAIN" <<'REMOTE'
set -euo pipefail
SHA="$1" TAG="$2" PROJECT_DIR="$3" DOMAIN="$4"
cd "$PROJECT_DIR"

BASE_IMAGE=$(docker inspect cli-proxy-api --format '{{.Image}}' | xargs docker image inspect --format '{{index .RepoTags 0}}')
PREV_IMAGE=$(grep -E '^CLI_PROXY_IMAGE=' .env | cut -d= -f2-)
echo "base image:   $BASE_IMAGE"
echo "current tag:  $PREV_IMAGE"

work=$(mktemp -d)
cp "/root/CLIProxyAPI.${SHA}" "$work/CLIProxyAPI"
chmod 0755 "$work/CLIProxyAPI"
cat > "$work/Dockerfile" <<EOF
FROM ${BASE_IMAGE}
COPY --chown=10001:10001 CLIProxyAPI /CLIProxyAPI/CLIProxyAPI
EOF
docker build -t "$TAG" "$work" >/dev/null
rm -rf "$work" "/root/CLIProxyAPI.${SHA}"

cp .env "/root/.env.bak-$(date -u +%Y%m%dT%H%M%SZ)"
sed -i "s|^CLI_PROXY_IMAGE=.*|CLI_PROXY_IMAGE=${TAG}|" .env
# --no-deps: this node reads its database over the shared tunnel, and the local
# postgres service must not be resurrected by a dependency start.
docker compose --env-file .env up -d --no-deps --force-recreate cli-proxy-api >/dev/null

# Wait for the node to answer, then confirm the version actually switched.
for _ in $(seq 1 60); do
  sleep 2
  if curl -fsS -o /dev/null http://127.0.0.1:8317/readyz 2>/dev/null; then break; fi
done
RUNNING=$(curl -fsS -D- -o /dev/null http://127.0.0.1:8317/readyz | tr -d '\r' | awk -F': ' 'tolower($1)=="x-cpa-version"{print $2}')
echo "running version: ${RUNNING:-<unknown>}"
if ! printf '%s' "${RUNNING:-}" | grep -q "$SHA"; then
  echo "version check failed; rolling back to ${PREV_IMAGE}" >&2
  sed -i "s|^CLI_PROXY_IMAGE=.*|CLI_PROXY_IMAGE=${PREV_IMAGE}|" .env
  # --no-deps: this node reads its database over the shared tunnel, and the local
# postgres service must not be resurrected by a dependency start.
docker compose --env-file .env up -d --no-deps --force-recreate cli-proxy-api >/dev/null
  exit 1
fi
echo "ok: ${TAG}"
echo "rollback: CLI_PROXY_IMAGE=${PREV_IMAGE} then docker compose up -d --force-recreate cli-proxy-api"
REMOTE

echo "== public check ${DOMAIN}/readyz"
curl -fsS -o /dev/null -w "readyz=%{http_code}\n" "${DOMAIN}/readyz"
curl -fsS -D- -o /dev/null "${DOMAIN}/readyz" | tr -d '\r' | grep -i '^x-cpa-version' || true
echo "done: ${TAG} on ${HOST} (${SHA})"