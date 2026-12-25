#!/usr/bin/env bash
# 소스 이미지 이름은 docker-compose.yml의 x-source-images만 소유한다.
# coordinator의 원장·자격·인증 준비를 확인한 뒤 의존 서비스를 교체한다.
# 일회성 이미지 namespace/tag 변경은 명시적 CLI와 Compose override만 쓴다.
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
if [[ -f "${SCRIPT_DIR}/lib/common.sh" ]]; then
  # shellcheck source=lib/common.sh
  source "${SCRIPT_DIR}/lib/common.sh"
else
  mtd_sanitize_git_env() { unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_COMMON_DIR GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_NAMESPACE GIT_PREFIX; }
fi
if [[ -f "${SCRIPT_DIR}/lib/docker-images.sh" ]]; then
  # shellcheck source=lib/docker-images.sh
  source "${SCRIPT_DIR}/lib/docker-images.sh"
else
  mtd_validate_image_namespace() { if [[ ! "${1}" =~ ^[A-Za-z0-9._/-]+$ || "${1}" == /* || "${1}" == */ || "${1}" == *//* ]]; then echo "잘못된 이미지 namespace입니다: ${1}" >&2; return 2; fi; }
  mtd_validate_image_tag() { if [[ -n "${1}" && ! "${1}" =~ ^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$ ]]; then echo "잘못된 이미지 tag입니다: ${1}" >&2; return 2; fi; }
  mtd_validate_bake_with_latest() { if [[ "${1}" == "1" && ( "${2}" != "1" || -z "${3}" || "${3}" == "latest" || "${3}" == "dev" ) ]]; then echo "--with-latest는 --multi-arch와 버전 --tag(latest·dev 제외)가 함께 필요합니다" >&2; return 2; fi; }
  mtd_reject_legacy_image_envs() { local k; for k in IMAGE_NAMESPACE IMAGE_TAG IMAGE_PULL_POLICY NO_CACHE; do if [[ -n "${!k:-}" ]]; then echo "${k} 환경변수 override는 지원하지 않습니다. 명시적 CLI 인자를 사용하세요." >&2; return 2; fi; done; }
fi
if [[ -f "${SCRIPT_DIR}/lib/deploy-common.sh" ]]; then
  # shellcheck source=lib/deploy-common.sh
  source "${SCRIPT_DIR}/lib/deploy-common.sh"
else
  mtd_deploy_set_mode() { if [[ "${MODE_WAS_SET:-0}" == "1" ]]; then echo "실행 모드는 하나만 지정할 수 있습니다" >&2; usage; exit 2; fi; MODE="$1"; MODE_WAS_SET=1; }
  mtd_deploy_cleanup_override_file() { if [[ -n "${OVERRIDE_FILE:-}" && -f "${OVERRIDE_FILE}" ]]; then rm -f -- "${OVERRIDE_FILE}"; fi; }
  mtd_deploy_verify_images() { local image label; for image in "${!UNIQUE_IMAGES[@]}"; do label="$(docker image inspect --format '{{index .Config.Labels "org.opencontainers.image.revision"}}' "${image}")"; if [[ "${label}" != "${EXPECTED_REVISION}" ]]; then echo "source image revision 불일치: ${image}: ${label:-<empty>} != ${EXPECTED_REVISION}" >&2; exit 1; fi; done; }
  mtd_deploy_verify_running_containers() { local service container_id label state; for service in "${BUILD_SERVICES[@]}"; do container_id="$(compose ps --all --quiet "${service}")"; if [[ -z "${container_id}" || "${container_id}" == *$'\n'* ]]; then echo "실행 source container를 하나로 확정할 수 없습니다: ${service}" >&2; exit 1; fi; state="$(docker inspect --format '{{.State.Status}}' "${container_id}")"; label="$(docker inspect --format '{{index .Config.Labels "org.opencontainers.image.revision"}}' "${container_id}")"; if [[ "${state}" != "running" || "${label}" != "${EXPECTED_REVISION}" ]]; then echo "실행 source container 검증 실패: ${service}: state=${state} revision=${label:-<empty>}" >&2; exit 1; fi; done; }
  mtd_deploy_wait_for_coordinator_ready() { local timeout="$1" ready_message="$2" exited_message="$3" timeout_message="$4" container_id health deadline; deadline=$((SECONDS + timeout)); while (( SECONDS < deadline )); do container_id="$(compose ps --all --quiet ls-coordinator)"; if [[ -n "${container_id}" && "${container_id}" != *$'\n'* ]]; then health="$(docker inspect --format '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "${container_id}")"; if [[ "${health}" == "healthy" ]]; then printf '%s container=%s\n' "${ready_message}" "${container_id:0:12}"; return 0; fi; if [[ "${health}" == "exited" || "${health}" == "dead" ]]; then printf '%s state=%s\n' "${exited_message}" "${health}" >&2; return 1; fi; fi; sleep 2; done; echo "${timeout_message}" >&2; return 1; }
fi


REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ALLOWLIST_PATH="${REPO_ROOT}/scripts/source-build-images.tsv"
MODE="deploy"
MODE_WAS_SET=0
IMAGE_NAMESPACE_OVERRIDE=""
IMAGE_TAG_OVERRIDE=""
NO_CACHE_REQUESTED=0
MULTI_ARCH=0
WITH_LATEST=0
OVERRIDE_FILE=""

usage() {
  echo "사용법: $0 [--check|--build-only|--verify|--list-images|--apply-access] [--namespace NAME] [--tag TAG|--dev] [--no-cache] [--multi-arch [--with-latest]]" >&2
}

set_mode() {
  mtd_deploy_set_mode "$@"
}

while [[ "$#" -gt 0 ]]; do
  case "$1" in
    --check) set_mode check; shift ;;
    --build-only) set_mode build; shift ;;
    --verify) set_mode verify; shift ;;
    --list-images) set_mode list; shift ;;
    --apply-access) set_mode apply-access; shift ;;
    --namespace)
      [[ "$#" -ge 2 ]] || { usage; exit 2; }
      IMAGE_NAMESPACE_OVERRIDE="$2"
      shift 2
      ;;
    --tag)
      [[ "$#" -ge 2 ]] || { usage; exit 2; }
      [[ -z "${IMAGE_TAG_OVERRIDE}" ]] || { echo "이미지 태그를 중복 지정했습니다" >&2; exit 2; }
      IMAGE_TAG_OVERRIDE="$2"
      shift 2
      ;;
    --dev)
      [[ -z "${IMAGE_TAG_OVERRIDE}" ]] || { echo "--dev와 --tag를 함께 쓸 수 없습니다" >&2; exit 2; }
      IMAGE_TAG_OVERRIDE="dev"
      shift
      ;;
    --no-cache) NO_CACHE_REQUESTED=1; shift ;;
    --multi-arch) MULTI_ARCH=1; shift ;;
    --with-latest) WITH_LATEST=1; shift ;;
    *) usage; exit 2 ;;
  esac
done

if [[ -n "${IMAGE_NAMESPACE_OVERRIDE}" ]]; then
  mtd_validate_image_namespace "${IMAGE_NAMESPACE_OVERRIDE}" || exit 2
fi
if [[ -n "${IMAGE_TAG_OVERRIDE}" ]]; then
  mtd_validate_image_tag "${IMAGE_TAG_OVERRIDE}" || exit 2
fi
if [[ "${NO_CACHE_REQUESTED}" == "1" && "${MODE}" != "build" && "${MODE}" != "deploy" ]]; then
  echo "--no-cache는 build/deploy 모드에서만 쓸 수 있습니다" >&2
  exit 2
fi

if [[ "${MULTI_ARCH}" == "1" && "${MODE}" != "build" ]]; then
  echo "--multi-arch는 --build-only와 함께만 쓸 수 있습니다(레지스트리로 바로 올립니다)" >&2
  exit 2
fi
mtd_validate_bake_with_latest "${WITH_LATEST}" "${MULTI_ARCH}" "${IMAGE_TAG_OVERRIDE}" || exit 2
mtd_reject_legacy_image_envs || exit 2

for command_name in git docker jq; do
  if ! command -v "${command_name}" >/dev/null 2>&1; then
    echo "필수 명령을 찾을 수 없습니다: ${command_name}" >&2
    exit 2
  fi
done
if [[ ! -f "${ALLOWLIST_PATH}" ]]; then
  echo "source-build 허용목록을 찾을 수 없습니다: ${ALLOWLIST_PATH}" >&2
  exit 2
fi

cleanup() {
  mtd_deploy_cleanup_override_file
}
trap cleanup EXIT

cd "${REPO_ROOT}"
# 호출 환경의 저장소 지정 변수는 cwd/-C 를 무시한다 — 아래 git 판정이 이 저장소만 보게 한다.
mtd_sanitize_git_env
EXPECTED_REVISION="$(git rev-parse --verify HEAD)"
git cat-file -e "${EXPECTED_REVISION}^{commit}"
if [[ -n "${IMAGE_REVISION:-}" && "${IMAGE_REVISION}" != "${EXPECTED_REVISION}" ]]; then
  echo "외부 IMAGE_REVISION이 actual HEAD와 다릅니다: ${IMAGE_REVISION} != ${EXPECTED_REVISION}" >&2
  exit 2
fi
export IMAGE_REVISION="${EXPECTED_REVISION}"

declare -a SOURCE_SERVICES=()
declare -a BUILD_SERVICES=()
declare -A EXPECTED_ROLES=()
declare -A IMAGE_OWNERS=()
while IFS=$'\t' read -r service image_owner role; do
  if [[ -z "${service}" || -z "${image_owner}" || -z "${role}" ]]; then
    echo "잘못된 source-build 허용목록 행입니다" >&2
    exit 2
  fi
  if [[ -n "${EXPECTED_ROLES[${service}]:-}" ]]; then
    echo "source-build 허용목록에 중복 서비스가 있습니다: ${service}" >&2
    exit 2
  fi
  case "${role}" in
    build) BUILD_SERVICES+=("${service}") ;;
    shared) ;;
    *) echo "지원하지 않는 source-build 역할입니다: ${service}=${role}" >&2; exit 2 ;;
  esac
  SOURCE_SERVICES+=("${service}")
  EXPECTED_ROLES["${service}"]="${role}"
  IMAGE_OWNERS["${service}"]="${image_owner}"
done < "${ALLOWLIST_PATH}"

if [[ "${#SOURCE_SERVICES[@]}" -ne 10 || "${#BUILD_SERVICES[@]}" -ne 9 ]]; then
  echo "source-build 허용목록 수가 계약과 다릅니다: services=${#SOURCE_SERVICES[@]} build=${#BUILD_SERVICES[@]}" >&2
  exit 2
fi
for service in "${SOURCE_SERVICES[@]}"; do
  owner="${IMAGE_OWNERS[${service}]}"
  if [[ -z "${EXPECTED_ROLES[${owner}]:-}" || "${EXPECTED_ROLES[${owner}]}" != "build" ]]; then
    echo "source image 정본 key가 build 소유자를 가리키지 않습니다: ${service}=${owner}" >&2
    exit 2
  fi
done

BASE_COMPOSE_JSON="$(docker compose -f docker-compose.yml --profile '*' config --format json)"
mapfile -t ACTUAL_BUILD_SERVICES < <(
  jq -r '.services | to_entries[] | select(.value.build != null) | .key' <<<"${BASE_COMPOSE_JSON}" | sort
)
mapfile -t EXPECTED_BUILD_SERVICES < <(printf '%s\n' "${SOURCE_SERVICES[@]}" | sort)
if [[ "${ACTUAL_BUILD_SERVICES[*]}" != "${EXPECTED_BUILD_SERVICES[*]}" ]]; then
  echo "Compose source-build 서비스가 명시적 허용목록과 다릅니다" >&2
  printf 'actual: %s\n' "${ACTUAL_BUILD_SERVICES[*]}" >&2
  printf 'expected: %s\n' "${EXPECTED_BUILD_SERVICES[*]}" >&2
  exit 2
fi

for service in "${SOURCE_SERVICES[@]}"; do
  owner="${IMAGE_OWNERS[${service}]}"
  service_image="$(jq -r --arg service "${service}" '.services[$service].image // empty' <<<"${BASE_COMPOSE_JSON}")"
  owner_image="$(jq -r --arg service "${owner}" '.services[$service].image // empty' <<<"${BASE_COMPOSE_JSON}")"
  if [[ -z "${service_image}" || "${service_image}" != "${owner_image}" ]]; then
    echo "Compose image와 정본 key가 다릅니다: ${service}=${owner}" >&2
    exit 2
  fi
done

declare -a COMPOSE_FILES=(-f docker-compose.yml)
if [[ -n "${IMAGE_NAMESPACE_OVERRIDE}" || -n "${IMAGE_TAG_OVERRIDE}" ]]; then
  override_json='{"services":{}}'
  for service in "${SOURCE_SERVICES[@]}"; do
    base_image="$(jq -r --arg service "${service}" '.services[$service].image' <<<"${BASE_COMPOSE_JSON}")"
    repository="${base_image%:*}"
    resolved_tag="${base_image##*:}"
    if [[ -n "${IMAGE_NAMESPACE_OVERRIDE}" ]]; then
      repository="${IMAGE_NAMESPACE_OVERRIDE}/${repository##*/}"
    fi
    if [[ -n "${IMAGE_TAG_OVERRIDE}" ]]; then
      resolved_tag="${IMAGE_TAG_OVERRIDE}"
    fi
    resolved_image="${repository}:${resolved_tag}"
    override_json="$(jq -c --arg service "${service}" --arg image "${resolved_image}" '.services[$service].image = $image' <<<"${override_json}")"
  done
  OVERRIDE_FILE="$(mktemp /tmp/mytradingdesk-compose-images.XXXXXX.json)"
  printf '%s\n' "${override_json}" > "${OVERRIDE_FILE}"
  COMPOSE_FILES+=(-f "${OVERRIDE_FILE}")
fi

# 접속 방식(access.conf)은 check·deploy·verify·apply-access 에서만 렌더해 합친다.
# --build-only·--list-images 는 access.conf 없이 base compose 만으로 동작한다.
case "${MODE}" in
  check|deploy|verify|apply-access)
    command -v python3 >/dev/null 2>&1 || { echo "필수 명령을 찾을 수 없습니다: python3" >&2; exit 2; }
    python3 "${REPO_ROOT}/scripts/configure-web-access.py" --render || { echo "웹 접속 설정 렌더 실패 — fail-closed" >&2; exit 1; }
    COMPOSE_FILES+=(-f "${REPO_ROOT}/data/web-access/compose.generated.json")
    ;;
esac

compose() {
  docker compose -p mytradingdesk "${COMPOSE_FILES[@]}" "$@"
}

# .env의 allowlist 키를 owner 파일로 옮긴다(값 출력 없음, 빈 값은 기존 파일 보존).
# 서비스별 값 없는 지문(파일 이름·mtime_ns·크기)을 라벨 보간 변수로 넘겨, 일반 compose up이
# 키 파일이 바뀐 서비스만 다시 만들게 한다. deploy 와 apply-access 가 같은 함수를 쓴다.
export_owner_secret_fingerprints() {
  command -v python3 >/dev/null 2>&1 || { echo "필수 명령을 찾을 수 없습니다: python3" >&2; exit 2; }
  local secret_fingerprints fingerprint_name fingerprint_value
  secret_fingerprints="$(python3 "${REPO_ROOT}/scripts/materialize-owner-secret-files.py" --fingerprints)"
  while IFS='=' read -r fingerprint_name fingerprint_value; do
    if [[ ! "${fingerprint_name}" =~ ^[A-Z_]+_OWNER_SECRET_FINGERPRINT$ || ! "${fingerprint_value}" =~ ^[0-9a-f]{64}$ ]]; then
      echo "owner secret 지문 출력 형식이 잘못됐습니다" >&2
      exit 1
    fi
    export "${fingerprint_name}=${fingerprint_value}"
  done <<<"${secret_fingerprints}"
}

COMPOSE_JSON="$(compose --profile '*' config --format json)"
declare -A RESOLVED_IMAGES=()
declare -A UNIQUE_IMAGES=()
for service in "${SOURCE_SERVICES[@]}"; do
  resolved_image="$(jq -r --arg service "${service}" '.services[$service].image // empty' <<<"${COMPOSE_JSON}")"
  resolved_revision="$(jq -r --arg service "${service}" '.services[$service].build.args.VCS_REF // empty' <<<"${COMPOSE_JSON}")"
  if [[ -z "${resolved_image}" || "${resolved_revision}" != "${EXPECTED_REVISION}" ]]; then
    echo "Compose source-build 매핑 또는 revision이 잘못됐습니다: ${service}" >&2
    exit 2
  fi
  RESOLVED_IMAGES["${service}"]="${resolved_image}"
  UNIQUE_IMAGES["${resolved_image}"]=1
done
if [[ "${#UNIQUE_IMAGES[@]}" -ne 9 ]]; then
  echo "고유 source image 수가 계약과 다릅니다: ${#UNIQUE_IMAGES[@]}" >&2
  exit 2
fi
for service in "${SOURCE_SERVICES[@]}"; do
  owner="${IMAGE_OWNERS[${service}]}"
  if [[ "${RESOLVED_IMAGES[${service}]}" != "${RESOLVED_IMAGES[${owner}]}" ]]; then
    echo "override 뒤 공유 image가 갈라졌습니다: ${service}=${owner}" >&2
    exit 2
  fi
done

# HEAD revision 라벨은 실제 빌드 입력이 그 커밋과 같을 때만 붙인다. 빌드 입력은 각 서비스의
# Compose build context 안에서 그 문맥의 .dockerignore(또는 <Dockerfile>.dockerignore)로
# 빠지지 않는 파일과 Dockerfile·ignore 파일·docker-compose.yml이다. 그중 수정·삭제·미추적·
# git 무시 파일이 하나라도 있으면 막고, 문맥 밖이거나 .dockerignore로 빠지는 파일은 허용한다.
# .dockerignore 해석은 Docker patternmatcher 규칙(ReadAll 정리, 마지막 일치 우선, 부모 경로
# 일치, 제외 디렉터리는 그 아래를 가리키는 ! 패턴이 없을 때만 건너뜀)을 따른다. 차이: 정규식
# 엔진이 Go RE2가 아니라 Python re이고, 빈 디렉터리는 입력으로 보지 않는다.
# 빌드 전과 빌드 뒤에 모두 확인해 빌드 중 HEAD 이동·파일 변경도 잡는다.
require_clean_build_inputs() {
  local stage="$1" current_head changed
  local -a context_args=()
  command -v python3 >/dev/null 2>&1 || { echo "필수 명령을 찾을 수 없습니다: python3" >&2; exit 2; }
  mapfile -t context_args < <(
    jq -r '.services[] | select(.build != null) | .build.context, (.build.dockerfile // "Dockerfile")' <<<"${COMPOSE_JSON}"
  )
  if ! current_head="$(git rev-parse --verify HEAD)" || (( ${#context_args[@]} == 0 )) \
    || ! changed="$(python3 - "${context_args[@]}" <<'PY'
import os, re, subprocess, sys


def compile_pattern(text):
    out, i, in_class = "^", 0, False
    while i < len(text):
        ch = text[i]
        i += 1
        if in_class:
            out += ch
            in_class = ch != "]"
        elif ch == "[":
            out, in_class = out + ch, True
        elif ch == "*":
            if i < len(text) and text[i] == "*":
                i += 1
                if i < len(text) and text[i] == "/":
                    i += 1
                out += ".*" if i >= len(text) else "(.*/)?"
            else:
                out += "[^/]*"
        elif ch == "?":
            out += "[^/]"
        elif ch == "\\":
            out += re.escape(text[i]) if i < len(text) else "\\\\"
            i += 1
        else:
            out += re.escape(ch)
    return re.compile(out + "$")


def load_patterns(path):
    patterns = []
    if not os.path.exists(path):
        return patterns
    for line in open(path, encoding="utf-8").read().splitlines():
        if line.startswith("#"):
            continue
        line = line.strip()
        if not line:
            continue
        negated = line[0] == "!"
        if negated:
            line = line[1:].strip()
        if line:
            line = os.path.normpath(line)
            if len(line) > 1 and line[0] == "/":
                line = line[1:]
        patterns.append((negated, line, compile_pattern(line)))
    return patterns


def excluded(patterns, rel):
    parents = rel.split("/")[:-1]
    matched = False
    for negated, _text, regex in patterns:
        if negated != matched:
            continue
        if regex.match(rel) or any(regex.match("/".join(parents[:k + 1])) for k in range(len(parents))):
            matched = not negated
    return matched


def first_included(context_abs, rel_dir, patterns):
    for current, dirs, files in os.walk(os.path.join(context_abs, rel_dir)):
        prefix = os.path.relpath(current, context_abs)
        prefix = "" if prefix == "." else prefix + "/"
        kept = []
        for name in dirs:
            rel = prefix + name
            if os.path.islink(os.path.join(current, name)):
                files.append(name)
            elif not excluded(patterns, rel) or any(n and (t + "/").startswith(rel + "/") for n, t, _ in patterns):
                kept.append(name)
        dirs[:] = kept
        for name in files:
            if not excluded(patterns, prefix + name):
                return prefix + name
    return None


top = os.path.realpath(subprocess.check_output(["git", "rev-parse", "--show-toplevel"], text=True).strip())
always = {"docker-compose.yml"}
contexts = []
for context, dockerfile in zip(sys.argv[1::2], sys.argv[2::2]):
    context_abs = os.path.realpath(context)
    context_rel = os.path.relpath(context_abs, top)
    if not os.path.isdir(context_abs) or context_rel == ".." or context_rel.startswith("../"):
        print(f"{context}: 저장소 안 빌드 문맥 디렉터리가 아님")
        continue
    dockerfile_abs = os.path.join(context_abs, dockerfile)
    ignore = dockerfile_abs + ".dockerignore"
    if not os.path.exists(ignore):
        ignore = os.path.join(context_abs, ".dockerignore")
    always.update(os.path.relpath(os.path.realpath(p), top) for p in (dockerfile_abs, ignore))
    contexts.append((context_abs, "" if context_rel == "." else context_rel + "/", load_patterns(ignore)))

raw = subprocess.check_output(["git", "status", "--porcelain=v1", "-z", "--ignored=traditional",
                               "--untracked-files=normal"], cwd=top).decode("utf-8", "surrogateescape")
entries, paths, i = raw.split("\0"), [], 0
while i < len(entries):
    entry = entries[i]
    i += 1
    if entry:
        paths.append(entry[3:])
        if "R" in entry[:2] or "C" in entry[:2]:
            paths.append(entries[i])
            i += 1

for path in paths:
    hit = path if path in always or (path.endswith("/") and any(p.startswith(path) for p in always)) else None
    for context_abs, prefix, patterns in contexts:
        if hit:
            break
        if path.endswith("/") and prefix.startswith(path):
            found = first_included(context_abs, "", patterns)
            hit = found and prefix + found
        elif path.startswith(prefix):
            rel = path[len(prefix):]
            found = first_included(context_abs, rel, patterns) if rel.endswith("/") else (
                None if excluded(patterns, rel) else rel)
            hit = found and prefix + found
    if hit:
        print(hit)
PY
)"; then
    echo "작업트리 상태를 확인할 수 없어 revision ${EXPECTED_REVISION}로 빌드하지 않습니다" >&2
    exit 2
  fi
  if [[ "${current_head}" != "${EXPECTED_REVISION}" || -n "${changed}" ]]; then
    echo "빌드 입력이 revision ${EXPECTED_REVISION}과 다릅니다(${stage}): HEAD=${current_head} 커밋되지 않은 빌드 입력 $(grep -c . <<<"${changed}")개" >&2
    [[ -z "${changed}" ]] || printf '%s\n' "${changed}" >&2
    exit 2
  fi
}

verify_images() {
  mtd_deploy_verify_images
}

verify_running_containers() {
  mtd_deploy_verify_running_containers
}

single_container_id() {
  local service="$1" container_id
  container_id="$(compose ps --all --quiet "${service}")"
  if [[ -z "${container_id}" || "${container_id}" == *$'\n'* ]]; then
    echo "실행 source container를 하나로 확정할 수 없습니다: ${service}" >&2
    return 1
  fi
  printf '%s\n' "${container_id}"
}

# Compose가 선언한 bind 마운트가 실제 실행 컨테이너에 살아 있는지 서비스별로 대조한다.
# 재부팅·재생성 뒤 중첩 bind(예: api-gateway의 /app/data/shared/last-known-quotes)가 빠진 채
# 컨테이너가 running 으로 보이는 사고를 잡는다. docker inspect 의 .Mounts(종류·RW)와 컨테이너
# 안 /proc/1/mountinfo(실제 마운트 지점·ro/rw)를 둘 다 본다.
verify_container_mounts() {
  local service container_id mounts_json mountinfo target read_only want_rw failed=0 line
  local -a declared=()
  for service in "${BUILD_SERVICES[@]}"; do
    container_id="$(single_container_id "${service}")" || exit 1
    mapfile -t declared < <(
      jq -r --arg service "${service}" \
        '.services[$service].volumes // [] | .[] | select(.type == "bind") | "\(.target)\t\(.read_only // false)"' <<<"${COMPOSE_JSON}"
    )
    (( ${#declared[@]} > 0 )) || continue
    mounts_json="$(docker inspect --format '{{json .Mounts}}' "${container_id}")"
    if ! mountinfo="$(docker exec "${container_id}" cat /proc/1/mountinfo)"; then
      echo "컨테이너 마운트 검증 실패: ${service}: /proc/1/mountinfo를 읽을 수 없습니다" >&2
      exit 1
    fi
    for line in "${declared[@]}"; do
      target="${line%%$'\t'*}"
      read_only="${line#*$'\t'}"
      want_rw=true
      [[ "${read_only}" != "true" ]] || want_rw=false
      if ! jq -e --arg target "${target}" --argjson rw "${want_rw}" \
        'any(.[]; .Destination == $target and .Type == "bind" and .RW == $rw)' <<<"${mounts_json}" >/dev/null; then
        echo "컨테이너 마운트 누락 또는 모드 불일치: ${service}: ${target} (ro=${read_only}, docker inspect .Mounts)" >&2
        failed=1
        continue
      fi
      if ! awk -v target="${target}" -v ro="${read_only}" '
        $5 == target { found = 1; n = split($6, opts, ","); mode = "rw"
          for (i = 1; i <= n; i++) if (opts[i] == "ro") mode = "ro"
          if ((ro == "true") == (mode == "ro")) ok = 1 }
        END { exit !(found && ok) }' <<<"${mountinfo}"; then
        echo "컨테이너 마운트 누락 또는 모드 불일치: ${service}: ${target} (ro=${read_only}, /proc/1/mountinfo)" >&2
        failed=1
      fi
    done
  done
  (( failed == 0 )) || exit 1
}

# 달력 소비자(api-gateway·core-engine·ls-market-feed)가 컨테이너 안에서 달력 자료를 실제로 읽는지 본다.
# 호스트 사용자의 data root 권한이 아니라 서비스 컨테이너 UID 기준이다(docker exec). 세 이미지 모두
# 셸·wget 이 있다(distroless 아님). core-engine 은 달력 실패를 health 게이트가 아니라 진단으로만
# 두므로 calendar_reader.status 를 직접 읽어야 한다. WTS reader 에는 reader_revision 이 없다.
verify_calendar_visibility() {
  local service container_id health_url status
  for service in api-gateway core-engine ls-market-feed; do
    container_id="$(single_container_id "${service}")" || exit 1
    if ! docker exec "${container_id}" test -r /app/data/shared/wts-calendar.json; then
      echo "달력 자료 가시성 검증 실패: ${service}: 컨테이너 안에서 /app/data/shared/wts-calendar.json을 읽을 수 없습니다" >&2
      exit 1
    fi
    case "${service}" in
      api-gateway) health_url="http://127.0.0.1:2997/health/ready" ;;
      core-engine) health_url="http://127.0.0.1:2998/health/ready" ;;
      ls-market-feed) health_url="http://127.0.0.1:8010/health/ready" ;;
    esac
    if ! status="$(docker exec "${container_id}" wget -qO- "${health_url}")"; then
      echo "달력 자료 가시성 검증 실패: ${service}: ${health_url} 준비 응답을 받지 못했습니다" >&2
      exit 1
    fi
    if [[ "${service}" != "ls-market-feed" && "$(jq -r '.calendar_reader.status // empty' <<<"${status}")" != "healthy" ]]; then
      echo "달력 자료 가시성 검증 실패: ${service}: calendar_reader.status != healthy" >&2
      exit 1
    fi
  done
}

wait_for_coordinator_ready() {
  mtd_deploy_wait_for_coordinator_ready "${COMPOSE_WAIT_TIMEOUT:-600}" \
    "LS coordinator 준비 상태 확인 완료:" \
    "LS coordinator가 ready 전 종료됐습니다:" \
    "LS coordinator ready 대기가 제한 시간을 넘었습니다"
}

case "${MODE}" in
  check)
    echo "source-build 계약 확인 완료: revision=${EXPECTED_REVISION} services=10 images=9"
    ;;
  list)
    printf '%s\n' "${!UNIQUE_IMAGES[@]}" | sort
    ;;
  build)
    build_args=(build)
    [[ "${NO_CACHE_REQUESTED}" == "0" ]] || build_args+=(--no-cache)
    require_clean_build_inputs "빌드 전"
    if [[ "${MULTI_ARCH}" == "1" ]]; then
      # buildx 는 다중 아키텍처 결과를 로컬 이미지로 적재하지 못하므로 레지스트리로 바로 올린다.
      # 그래서 로컬 revision 라벨 대조·push-images.sh 는 거치지 않는다(라벨은 Dockerfile 의 VCS_REF).
      bake_args=(buildx bake)
      for bake_file in "${COMPOSE_FILES[@]}"; do [[ "${bake_file}" == "-f" ]] || bake_args+=(-f "${bake_file}"); done
      bake_args+=(--set "*.platform=linux/amd64" --set "*.platform=linux/arm64")
      [[ "${NO_CACHE_REQUESTED}" == "0" ]] || bake_args+=(--no-cache)
      # bake 는 임시 Compose override 의 이미지 이름을 받지 않으므로 최종 태그를 항상 직접 지정한다.
      for service in "${BUILD_SERVICES[@]}"; do
        bake_args+=(--set "${service}.tags=${RESOLVED_IMAGES[${service}]}")
        [[ "${WITH_LATEST}" == "0" ]] || bake_args+=(--set "${service}.tags=${RESOLVED_IMAGES[${service}]%:*}:latest")
      done
      # 1단계: 게시 없이 빌드(빌더 캐시에만) → 입력 검사 → 2단계: 같은 인자로 --push(캐시 적중).
      docker "${bake_args[@]}" "${BUILD_SERVICES[@]}"
      require_clean_build_inputs "빌드 뒤(게시 전)"
      docker "${bake_args[@]}" --push "${BUILD_SERVICES[@]}"
      require_clean_build_inputs "빌드 뒤"
      echo "다중 아키텍처(amd64,arm64) 빌드·게시 완료: revision=${EXPECTED_REVISION} images=9"
    else
      compose "${build_args[@]}" "${BUILD_SERVICES[@]}"
      require_clean_build_inputs "빌드 뒤"
      verify_images
      echo "source image 빌드 확인 완료: revision=${EXPECTED_REVISION} images=9"
    fi
    ;;
  verify)
    verify_images
    verify_running_containers
    verify_container_mounts
    verify_calendar_visibility
    echo "배포 revision 확인 완료: revision=${EXPECTED_REVISION} images=9 containers=9"
    ;;
  deploy)
    build_args=(build)
    [[ "${NO_CACHE_REQUESTED}" == "0" ]] || build_args+=(--no-cache)
    require_clean_build_inputs "빌드 전"
    compose "${build_args[@]}" "${BUILD_SERVICES[@]}"
    require_clean_build_inputs "빌드 뒤"
    export_owner_secret_fingerprints
    # coordinator의 실제 readiness를 확인한 뒤 core/feed 등 소비자를 시작한다.
    compose up -d --no-deps ls-coordinator
    wait_for_coordinator_ready
    compose up -d --wait --wait-timeout "${COMPOSE_WAIT_TIMEOUT:-600}"
    verify_images
    verify_running_containers
    verify_container_mounts
    verify_calendar_visibility
    echo "Compose 배포 완료: revision=${EXPECTED_REVISION} images=9 containers=9"
    ;;
  apply-access)
    # 이미지 재빌드 없이 접속 방식만 반영: web 을 먼저 내리고 api → web 순으로 다시 만든다.
    export_owner_secret_fingerprints
    verify_images
    compose stop web-gateway
    compose up -d --no-deps --force-recreate --wait --wait-timeout "${COMPOSE_WAIT_TIMEOUT:-600}" api-gateway
    compose up -d --no-deps --force-recreate --wait --wait-timeout "${COMPOSE_WAIT_TIMEOUT:-600}" web-gateway
    verify_images && verify_running_containers && verify_container_mounts && verify_calendar_visibility
    echo "웹 접속 설정 적용 완료: revision=${EXPECTED_REVISION} (이미지 재빌드 없음)"
    ;;
esac
