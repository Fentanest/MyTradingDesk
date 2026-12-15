#!/usr/bin/env bash
# Python 실행 파일 대용(MTD_TEST_PYTHON 기본값). 검증용 Python 을 호스트 venv 가
# 아니라 제품과 같은 Python 이미지에서 돌린다 — 기반 이미지는 제품 Dockerfile
# (apps/tradingagents/Dockerfile)의 마지막 FROM 을 그대로 읽는다. 그 위에 검증 의존
# (pytest·PyYAML·httpx·requests·redis·Ruff 0.16·git·jq)만 얹고, 저장소·git 공통 디렉터리는
# 같은 절대 경로로 마운트한다. 검사가 부르는 생성·형식 도구(node·gofmt·rustfmt·rg·
# docker CLI)는 커밋된 생성물과 같은 판을 쓰도록 호스트 설치본을 읽기 전용으로 붙인다.
# 호스트 node 가 시스템 디렉터리(/usr/bin 등)에 있으면 이미지의 nodejs 를 쓴다.
set -euo pipefail
# 호출 환경의 저장소 지정 변수는 -C 를 무시한다 — 마운트할 git 공통 디렉터리는 이 저장소의 것이어야 한다.
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_COMMON_DIR GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_NAMESPACE GIT_PREFIX

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
dockerfile="${ROOT}/apps/tradingagents/Dockerfile"
base="$(awk 'toupper($1) == "FROM" { image = $2 } END { print image }' "${dockerfile}")"
if [[ -z "${base}" ]]; then
  echo "제품 Dockerfile 에서 Python 기반 이미지를 읽지 못했습니다: ${dockerfile}" >&2
  exit 2
fi
recipe="FROM ${base}
RUN apt-get update && apt-get install -y --no-install-recommends git jq nodejs && rm -rf /var/lib/apt/lists/* \\
 && pip install --no-cache-dir 'pytest>=8.0' 'PyYAML>=6.0.2' httpx requests 'redis>=5.0' 'ruff==0.16.0'"
tag="mytradingdesk-test-python:$(printf '%s' "${recipe}" | sha256sum | cut -c1-12)"
if ! docker image inspect "${tag}" >/dev/null 2>&1; then
  printf '%s\n' "${recipe}" | docker build --quiet -t "${tag}" - >&2
fi

mounts=(-v "${ROOT}:${ROOT}")
git_common="$(git -C "${ROOT}" rev-parse --path-format=absolute --git-common-dir)"
case "${git_common}/" in
  "${ROOT}/"*) ;;
  *) mounts+=(-v "${git_common}:${git_common}") ;;
esac
tool_path=""
go_env=()
# Architecture contracts use the host Go toolchain and its downloaded modules
# to resolve dependencies while this container stays offline.
if command -v go >/dev/null 2>&1; then
  go_root="$(go env GOROOT)"
  go_mod_cache="$(go env GOMODCACHE)"
  mounts+=(-v "${go_root}:${go_root}:ro")
  # Distro Go packages can place the standard library outside GOROOT.
  go_src="$(readlink -f "${go_root}/src")"
  [[ "${go_src}" == "${go_root}/src" ]] || mounts+=(-v "${go_src}:${go_src}:ro")
  [[ ! -d "${go_mod_cache}" ]] || mounts+=(-v "${go_mod_cache}:/opt/host-go-mod:ro")
  tool_path="${go_root}/bin"
  go_env=(-e "GOROOT=${go_root}" -e GOMODCACHE=/opt/host-go-mod -e GOTOOLCHAIN=local)
fi
single_tools=(rg docker)
for tool in node gofmt rustfmt; do
  found="$(command -v "${tool}" || true)"
  [[ -n "${found}" ]] || continue
  case "${tool}" in
    node|gofmt) dir="$(dirname "$(dirname "$(readlink -f "${found}")")")" ;;  # nvm 판 전체·GOROOT
    rustfmt) dir="${CARGO_HOME:-${HOME}/.cargo}" ;;
  esac
  # 시스템 디렉터리(/usr 등)는 통째로 붙이면 이미지의 Python 을 가린다. 그때 node 는
  # 이미지에 설치한 판을 쓰고, gofmt·rustfmt 는 실행 파일 하나만 붙인다.
  case "${dir}" in
    /|/usr|/usr/local|/bin|/sbin|/lib|/opt|/home|"${HOME}")
      [[ "${tool}" == node ]] || single_tools+=("${tool}")
      continue ;;
  esac
  [[ "${tool}" != rustfmt || "${found}" == "${dir}/bin/"* ]] || { single_tools+=(rustfmt); continue; }
  [[ "${tool}" == rustfmt ]] && mounts+=(-v "${RUSTUP_HOME:-${HOME}/.rustup}:${RUSTUP_HOME:-${HOME}/.rustup}:ro")
  mounts+=(-v "${dir}:${dir}:ro")
  tool_path="${tool_path}:${dir}/bin"
done
# 단일 실행 파일 도구는 파일만 붙인다(호스트 /usr/bin 을 덮지 않는다).
for tool in "${single_tools[@]}"; do
  found="$(command -v "${tool}" || true)"
  [[ -n "${found}" && -x "${found}" ]] || continue
  mounts+=(-v "$(readlink -f "${found}"):/opt/host-tools/${tool}:ro")
done
tool_path="${tool_path}:/opt/host-tools"
[[ -d /usr/libexec/docker/cli-plugins ]] && mounts+=(-v /usr/libexec/docker/cli-plugins:/usr/libexec/docker/cli-plugins:ro)

exec docker run --rm -i --network none -u "$(id -u):$(id -g)" \
  "${mounts[@]}" -w "${PWD}" \
  -e HOME=/tmp -e PYTHONDONTWRITEBYTECODE=1 -e PYTHONPATH="${ROOT}/apps/tradingagents" \
  -e RUSTUP_HOME="${RUSTUP_HOME:-${HOME}/.rustup}" -e CARGO_HOME="${CARGO_HOME:-${HOME}/.cargo}" \
  -e TZ -e GOCACHE=/tmp/go-build \
  "${go_env[@]}" \
  -e PATH="${tool_path#:}:/usr/local/bin:/usr/bin:/bin" \
  --entrypoint python "${tag}" "$@"
