#!/usr/bin/env bash
# 소스 이미지 이름/빌드 집합은 deploy-compose.sh가 Compose 정본과 TSV를 대조한다.
# 이 호환 진입점은 명시적 CLI override를 그대로 넘겨 빌드한 뒤 같은 집합을 푸시한다.
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
declare -a DEPLOY_ARGS=(--build-only)
declare -a PUSH_ARGS=()
MULTI_ARCH=0

while [[ "$#" -gt 0 ]]; do
  case "$1" in
    --namespace|--tag)
      [[ "$#" -ge 2 ]] || { echo "사용법: $0 [--namespace NAME] [--tag TAG|--dev] [--no-cache] [--multi-arch] [--with-latest]" >&2; exit 2; }
      DEPLOY_ARGS+=("$1" "$2")
      PUSH_ARGS+=("$1" "$2")
      shift 2
      ;;
    --dev)
      DEPLOY_ARGS+=(--dev)
      PUSH_ARGS+=(--dev)
      shift
      ;;
    --multi-arch)
      DEPLOY_ARGS+=(--multi-arch)
      MULTI_ARCH=1
      shift
      ;;
    --with-latest)
      DEPLOY_ARGS+=(--with-latest)
      PUSH_ARGS+=(--with-latest)
      shift
      ;;
    --no-cache)
      DEPLOY_ARGS+=(--no-cache)
      shift
      ;;
    *)
      echo "사용법: $0 [--namespace NAME] [--tag TAG|--dev] [--no-cache] [--multi-arch] [--with-latest]" >&2
      exit 2
      ;;
  esac
done

"${ROOT_DIR}/scripts/deploy-compose.sh" "${DEPLOY_ARGS[@]}"
# --multi-arch 는 buildx bake 가 레지스트리로 바로 올리므로 별도 push 가 없다.
[[ "${MULTI_ARCH}" == "1" ]] || "${ROOT_DIR}/scripts/push-images.sh" "${PUSH_ARGS[@]}"
