#!/usr/bin/env bash
# 실행 컨테이너의 LS REST 자격증명 소유자가 coordinator 하나인지 값 노출 없이 검사한다.
# WTS-KEY-FILES: coordinator도 앱키·시크릿을 owner 파일로 읽으므로 어떤 컨테이너 env에도
# LS_PROD_APP/SEC 값이 있으면 안 되고, LS REST URL은 coordinator만 가진다.
set -euo pipefail

PROJECT_ROOT="${LS_EGRESS_PROJECT_ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)}"
# shellcheck source=lib/docker-runtime-gate.sh
source "${PROJECT_ROOT}/scripts/lib/docker-runtime-gate.sh"
PROJECT_NAME="$(mtd_runtime_project_name "${PROJECT_ROOT}" "mytradingdesk")"
owners=0
checked=0

cd "$PROJECT_ROOT"
coordinator_container="$(mtd_runtime_single_container "${PROJECT_NAME}" ls-coordinator)" || exit 5
coordinator_id="$(docker inspect -f '{{.Id}}' "$coordinator_container")" || {
  echo "runtime gate: cannot inspect the expected ls-coordinator container" >&2
  exit 5
}

if declare -F mtd_runtime_list_running_containers >/dev/null 2>&1; then
  mapfile -t running_containers < <(mtd_runtime_list_running_containers "${PROJECT_NAME}")
else
  mapfile -t running_containers < <(docker ps -q --filter label=com.docker.compose.project=mytradingdesk)
fi
[ "${#running_containers[@]}" -gt 0 ] || {
  echo "runtime gate: no running containers were found" >&2
  exit 5
}

for container in "${running_containers[@]}"; do
  container_id="$(docker inspect -f '{{.Id}}' "$container")" || {
    echo "runtime gate: cannot inspect running container $container" >&2
    exit 5
  }
  environment_text="$(docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' "$container")" || {
    echo "runtime gate: cannot inspect environment for running container $container" >&2
    exit 5
  }
  mapfile -t environment <<<"$environment_text"
  checked=$((checked + 1))
  app=""
  secret=""
  url=""
  for item in "${environment[@]}"; do
    case "$item" in
      LS_PROD_APP=*) app="${item#LS_PROD_APP=}" ;;
      LS_PROD_SEC=*) secret="${item#LS_PROD_SEC=}" ;;
      LS_PROD_URL=*) url="${item#LS_PROD_URL=}" ;;
    esac
  done
  if [ "$container_id" = "$coordinator_id" ]; then
    [ -n "$url" ] || {
      echo "runtime gate: ls-coordinator is missing the LS REST url" >&2
      exit 5
    }
    [ -z "$app" ] && [ -z "$secret" ] || {
      echo "runtime gate: ls-coordinator exposes LS REST credentials in its environment" >&2
      exit 5
    }
    owners=$((owners + 1))
  elif [ -n "$app" ] || [ -n "$secret" ] || [ -n "$url" ]; then
    echo "runtime gate: non-egress running container owns LS REST material: $container" >&2
    exit 5
  fi
done

[ "$owners" -eq 1 ] || {
  echo "runtime gate: expected one LS REST owner, found $owners" >&2
  exit 5
}

echo "LS runtime credential gate OK: project=mytradingdesk project-running=$checked owner=1 non-egress=empty"
