#!/usr/bin/env bash
# TradingAgents 제품 이미지(apps/tradingagents/Dockerfile) 기반 테스트 Python 러너.
# 로컬 전용 이미지 이름에 의존하지 않고 제품 Dockerfile 에서 결정적 태그 이미지를 직접 빌드한 뒤
# pytest>=8.0 레이어만 얹어 --network none, 읽기 전용 소스 스냅샷(/src:ro)으로 실행한다.
# 호스트 .env*·data/ 는 빌드 컨텍스트와 실행 마운트 모두에서 제외한다.
set -euo pipefail
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_COMMON_DIR GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_NAMESPACE GIT_PREFIX

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ta_dir="${ROOT}/apps/tradingagents"
py_shared_dir="${ROOT}/apps/py-shared"
docs_dir="${ROOT}/docs/tradingagents"

for required_file in \
  "${ta_dir}/Dockerfile" \
  "${ta_dir}/pyproject.toml" \
  "${ta_dir}/requirements.txt" \
  "${ta_dir}/docker-entrypoint.sh" \
  "${py_shared_dir}/pyproject.toml" \
  "${py_shared_dir}/mtd_shared/__init__.py"; do
  if [[ ! -f "${required_file}" ]]; then
    echo "필수 TradingAgents 빌드 입력을 찾을 수 없습니다: ${required_file}" >&2
    exit 2
  fi
done

base_hash="$(
  {
    printf '=== Dockerfile ===\n'
    cat "${ta_dir}/Dockerfile"
    printf '\n=== pyproject.toml ===\n'
    cat "${ta_dir}/pyproject.toml"
    printf '\n=== requirements.txt ===\n'
    cat "${ta_dir}/requirements.txt"
    printf '\n=== docker-entrypoint.sh ===\n'
    cat "${ta_dir}/docker-entrypoint.sh"
    printf '\n=== py-shared ===\n'
    (cd "${py_shared_dir}" && find pyproject.toml mtd_shared -type f -print0 |
      LC_ALL=C sort -z | xargs -0 sha256sum)
  } | sha256sum | cut -c1-12
)"
base_tag="mytradingdesk-tradingagents-base:${base_hash}"

test_recipe="FROM ${base_tag}
RUN pip install --no-cache-dir 'pytest>=8.0'"

test_hash="$(
  {
    printf 'base=%s\n' "${base_hash}"
    printf '%s\n' "${test_recipe}"
  } | sha256sum | cut -c1-12
)"
tag="mytradingdesk-test-tradingagents:${test_hash}"

cleanup_dirs=()
cleanup() {
  local dir
  for dir in "${cleanup_dirs[@]}"; do
    [[ -n "${dir}" ]] && rm -rf -- "${dir}"
  done
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

if ! docker image inspect "${tag}" >/dev/null 2>&1; then
  if ! docker image inspect "${base_tag}" >/dev/null 2>&1; then
    build_ctx="$(mktemp -d "${TMPDIR:-/tmp}/mytradingdesk-ta-build.XXXXXX")"
    cleanup_dirs+=("${build_ctx}")
    mkdir -p "${build_ctx}/apps/tradingagents" "${build_ctx}/apps/py-shared"
    tar -C "${ta_dir}" \
      --exclude='.env*' \
      --exclude='data' \
      --exclude='.pytest_cache' \
      --exclude='.ruff_cache' \
      --exclude='__pycache__' \
      -cf - . | tar -C "${build_ctx}/apps/tradingagents" -xf -
    tar -C "${py_shared_dir}" \
      --exclude='.env*' \
      --exclude='data' \
      --exclude='.pytest_cache' \
      --exclude='.ruff_cache' \
      --exclude='__pycache__' \
      -cf - . | tar -C "${build_ctx}/apps/py-shared" -xf -
    docker build --quiet -f "${build_ctx}/apps/tradingagents/Dockerfile" -t "${base_tag}" "${build_ctx}" >&2
    rm -rf -- "${build_ctx}"
  fi
  printf '%s\n' "${test_recipe}" | docker build --quiet -t "${tag}" - >&2
fi

snapshot="$(mktemp -d "${TMPDIR:-/tmp}/mytradingdesk-ta-src.XXXXXX")"
cleanup_dirs+=("${snapshot}")
mkdir -p "${snapshot}/apps/tradingagents" "${snapshot}/apps/py-shared"
tar -C "${ta_dir}" \
  --exclude='.env*' \
  --exclude='data' \
  --exclude='.pytest_cache' \
  --exclude='.ruff_cache' \
  --exclude='__pycache__' \
  -cf - . | tar -C "${snapshot}/apps/tradingagents" -xf -
tar -C "${py_shared_dir}" \
  --exclude='.env*' \
  --exclude='data' \
  --exclude='.pytest_cache' \
  --exclude='.ruff_cache' \
  --exclude='__pycache__' \
  -cf - . | tar -C "${snapshot}/apps/py-shared" -xf -

if [[ -d "${docs_dir}" ]]; then
  mkdir -p "${snapshot}/docs/tradingagents"
  tar -C "${docs_dir}" --exclude='.env*' -cf - . | tar -C "${snapshot}/docs/tradingagents" -xf -
fi

rc=0
docker run --rm -i --network none -u "$(id -u):$(id -g)" \
  -v "${snapshot}:/src:ro" \
  -w /src/apps/tradingagents \
  -e HOME=/tmp \
  -e PYTHONDONTWRITEBYTECODE=1 \
  -e PYTHONPATH=/src/apps/tradingagents:/src/apps/py-shared \
  -e DEEPSEEK_API_KEY=placeholder \
  -e TRADINGAGENTS_CREDENTIALS_DIR= \
  -e TRADINGAGENTS_REQUIRED_CREDENTIAL_FILES= \
  -e TZ \
  --entrypoint python "${tag}" "$@" || rc=$?
exit "${rc}"
