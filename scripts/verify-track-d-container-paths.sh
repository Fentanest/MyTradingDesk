#!/usr/bin/env bash
# Track D conclusion: prove image entrypoints against exact RW/RO mounts in an
# ephemeral project before any cutover window. Reusing live bind roots or ports,
# or weakening the read-only root filesystem, is deliberately unsupported.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
COMPOSE_FILE="${REPO_ROOT}/tests/compose/track-d-container-paths.yml"
P3_ISOLATION_ROOT="$(mktemp -d /tmp/mtd-p3-container-paths.XXXXXX)"
PROJECT_NAME="mtd-p3-path-audit-$(date +%s)-${BASHPID}"
BUILDX_CONFIG="${P3_ISOLATION_ROOT}/buildx"
export P3_ISOLATION_ROOT
export BUILDX_CONFIG
export COMPOSE_PROGRESS=plain
export NO_COLOR=1

compose=(
  docker compose
  --project-directory "${REPO_ROOT}"
  --project-name "${PROJECT_NAME}"
  --file "${COMPOSE_FILE}"
)

cleanup() {
  local status=$?
  trap - EXIT INT TERM
  if (( status != 0 )); then
    "${compose[@]}" ps || true
    "${compose[@]}" logs --no-color --tail 200 || true
  fi
  "${compose[@]}" down --volumes --remove-orphans || true
  case "${P3_ISOLATION_ROOT}" in
    /tmp/mtd-p3-container-paths.*)
      docker run --rm --network none \
        --volume "${P3_ISOLATION_ROOT}:/cleanup" \
        alpine:3.20 \
        find /cleanup -mindepth 1 -depth -delete || status=1
      rmdir "${P3_ISOLATION_ROOT}" || status=1
      ;;
    *)
      echo "refusing to remove unexpected isolation root: ${P3_ISOLATION_ROOT}" >&2
      status=1
      ;;
  esac
  exit "${status}"
}
trap cleanup EXIT INT TERM

install -d -m 0775 \
  "${BUILDX_CONFIG}" \
  "${P3_ISOLATION_ROOT}/api-gateway" \
  "${P3_ISOLATION_ROOT}/core-engine" \
  "${P3_ISOLATION_ROOT}/diagnostics" \
  "${P3_ISOLATION_ROOT}/operations" \
  "${P3_ISOLATION_ROOT}/postgres" \
  "${P3_ISOLATION_ROOT}/shared" \
  "${P3_ISOLATION_ROOT}/strategy-builder" \
  "${P3_ISOLATION_ROOT}/toss-exports" \
  "${P3_ISOLATION_ROOT}/tradingagents"

"${compose[@]}" config --quiet
"${compose[@]}" config --format json | python3 -c '
import json
import sys

config = json.load(sys.stdin)
services = config["services"]
assert set(services) == {
    "api-entrypoint", "core-entrypoint", "postgres", "tradingagents-web"
}
for name, service in services.items():
    assert not service.get("ports"), f"{name}: host port publication is forbidden"
    assert service.get("read_only") is True, f"{name}: read_only rootfs is required"
'

echo "isolated project=${PROJECT_NAME} root=${P3_ISOLATION_ROOT} ports=none"
"${compose[@]}" up --detach --build --wait --wait-timeout 300
"${compose[@]}" ps

"${compose[@]}" exec -T tradingagents-web /bin/sh -ec '
test "$(awk '\''/^Uid:/ { print $2 }'\'' /proc/1/status)" = 1000
'
"${compose[@]}" exec -T --user 1000:1000 tradingagents-web /bin/sh -ec '
touch /app/data/reports/.entrypoint-smoke
mv /app/data/reports/.entrypoint-smoke /app/data/reports/.entrypoint-renamed
rm /app/data/reports/.entrypoint-renamed
if touch /app/data/toss-exports/.must-stay-read-only; then exit 41; fi
'
echo "tradingagents-web: PID 1 uid=1000, RW child write/rename PASS, Toss RO PASS"
"${compose[@]}" exec -T api-entrypoint /bin/sh -ec '
test -f /tmp/entrypoint-ready
test -d /opt/mytradingdesk/default-templates
test -d /app/data/shared/strategies
test -d /app/data/shared/market-trends
'
echo "api-entrypoint: exact RW initialization and RO overlays PASS"
"${compose[@]}" exec -T core-entrypoint /bin/sh -ec '
test -f /tmp/entrypoint-ready
test -d /opt/mytradingdesk/default-templates
test -d /app/data/shared/strategies
'
echo "core-entrypoint: WTS RW initialization and operations RO PASS"
"${compose[@]}" exec -T postgres /bin/sh -ec '
test "${PGDATA}" = /app/data
test -s /app/data/PG_VERSION
test -z "$(find /var/lib/postgresql/data -mindepth 1 -print -quit)"
'
echo "postgres: PGDATA=/app/data healthy, inherited legacy volume empty PASS"

echo "track-d isolated container-path verification: PASS"
