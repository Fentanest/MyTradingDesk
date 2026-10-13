#!/usr/bin/env bash
# 실행 컨테이너의 LS REST 자격증명 소유자가 coordinator 하나인지 값 노출 없이 검사한다.
set -euo pipefail

PROJECT_ROOT="${LS_EGRESS_PROJECT_ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)}"
owners=0
checked=0

cd "$PROJECT_ROOT"
coordinator_container="$(docker compose -p mytradingdesk ps -q ls-coordinator)"
[ -n "$coordinator_container" ] && [ "$(wc -w <<<"$coordinator_container")" -eq 1 ] || {
  echo "runtime gate: expected exactly one active ls-coordinator container" >&2
  exit 5
}
coordinator_id="$(docker inspect -f '{{.Id}}' "$coordinator_container")" || {
  echo "runtime gate: cannot inspect the expected ls-coordinator container" >&2
  exit 5
}

mapfile -t running_containers < <(docker ps -q --filter label=com.docker.compose.project=mytradingdesk)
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
    [ -n "$app" ] && [ -n "$secret" ] && [ -n "$url" ] || {
      echo "runtime gate: ls-coordinator is missing an LS REST credential/url" >&2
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
