#!/usr/bin/env bash
# 저장소 전체 검증의 단일 진입점. 테스트·린트 로직은 여기서 다시 구현하지 않고
# 각 언어 도구와 기존 정본 스크립트를 순서대로 호출한다.
#
# --baseline은 Phase 1용이라 FAST TZ 행렬(strict)과 호스트 계약 테스트만 실행한다. 컨테이너
# 전체 Python 스위트를 호스트 의존성으로 흉내 내는 방식은 환경 계약을 바꾸므로 기각했고,
# --full에서 기존 tz-matrix의 context-full/agents-full 컨테이너 경로와
# TradingAgents 제품 이미지 기반 전체 pytest(scripts/container-tradingagents-python.sh)를 호출한다.
# Go/TypeScript 경로는 동적 탐색하지 않고 정본 모듈 허용목록으로 고정해 새 패키지가
# 검증 없이 조용히 편입되는 일을 막는다. Track 9 생성물은 baseline 대상이 아니며,
# 전체 재생성 뒤 파일 단위 명시 허용목록의 diff가 언제나 0이어야 한다.
# 캔들 적재·수리 계약은 분리했으며, 현역 shell 계약은 upstream 병합 1종이다.
# N17 writer authority 실제 Redis 경계는 baseline/full 공통 필수다. 두 모드
# 모두 운영과 분리된 REDIS_TEST_URL이 없으면 미확인으로 종료한다.
# 검증용 Python 기본값은 scripts/container-python.sh — 제품 Dockerfile 과 같은
# Python 이미지에서 돈다(호스트 venv 비의존). 실제 Rust 프로세스를 빌드·기동하는
# WTS startup 시험만 표준 라이브러리 전용이라 호스트 python3 로 돈다.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
if [[ -f "${SCRIPT_DIR}/lib/validate-common.sh" ]]; then
  # shellcheck source=lib/validate-common.sh
  source "${SCRIPT_DIR}/lib/validate-common.sh"
else
  prune_old_tz_evidence() {
    local base="$1" entry name
    [[ -d "${base}" && ! -L "${base}" ]] || return 0
    while IFS= read -r entry; do
      name="${entry##*/}"
      [[ -d "${entry}" && ! -L "${entry}" ]] || continue
      [[ "${name}" =~ ^[0-9]{8}T[0-9]{6}Z$ ]] || continue
      rm -rf -- "${entry}"
    done < <(find "${base}" -mindepth 1 -maxdepth 1 -type d -mtime +14 -print 2>/dev/null)
  }
  mtd_validate_init_cache() {
    validation_tmp="$(mktemp -d "${TMPDIR:-/tmp}/validate-all.XXXXXX")"
    trap 'rm -rf "${validation_tmp}"' EXIT
    validation_go_cache="${MTD_GO_CACHE:-${validation_tmp}/go-build}"
    mkdir -p "${validation_go_cache}"
    export GOCACHE="${validation_go_cache}"
  }
  run_step() { local label="$1"; shift; echo; echo "════ ${label}"; "$@"; }
  run_in_dir() { local label="$1" directory="$2"; shift 2; echo; echo "════ ${label}"; (cd "${ROOT}/${directory}" && "$@"); }
fi

# 계약 시험이 함수만 source 해서 쓸 수 있게, 실행일 때만 본문을 계속한다.
if [[ "${BASH_SOURCE[0]}" != "${0}" ]]; then
  return 0
fi

TEST_PYTHON="${MTD_TEST_PYTHON:-${ROOT}/scripts/container-python.sh}"
BASELINE_MANIFEST="${ROOT}/scripts/validation-warning-baseline.json"

usage() {
  echo "사용법: scripts/validate-all.sh --baseline|--full"
  echo "  --baseline  FAST strict TZ + 호스트 계약 + 코드별 경고 기준선 (Phase 1)"
  echo "  --full      all --strict TZ + TradingAgents 전체 pytest + 컨테이너 전체 Python 경로"
  echo "  공통        N17용 격리 REDIS_TEST_URL 필수 (운영 Redis 사용 금지)"
}

if [[ $# -ne 1 ]]; then
  usage >&2
  exit 2
fi
case "$1" in
  --baseline) validation_mode="baseline" ;;
  --full) validation_mode="full" ;;
  --help|-h) usage; exit 0 ;;
  *) usage >&2; exit 2 ;;
esac

if [[ ! -x "${TEST_PYTHON}" ]]; then
  echo "검증용 Python을 찾을 수 없습니다: ${TEST_PYTHON}" >&2
  exit 2
fi
for required_tool in cargo go npm python3; do
  if ! command -v "${required_tool}" >/dev/null 2>&1; then
    echo "필수 도구를 찾을 수 없습니다: ${required_tool}" >&2
    exit 2
  fi
done
if [[ -z "${MTD_TEST_PYTHON:-}" || "${validation_mode}" == "full" ]] && ! command -v docker >/dev/null 2>&1; then
  echo "검증용 Python 컨테이너(또는 --full)에 필요한 docker를 찾을 수 없습니다" >&2
  exit 2
fi
# Rust 지문 대조 시험(P16)이 프런트 node_modules 를 직접 실행한다 — Rust 단계 전에 확인한다.
for node_package in apps/open-trading-api/frontend-shared apps/open-trading-api/strategy_builder/frontend tests/e2e; do
  if [[ ! -d "${ROOT}/${node_package}/node_modules" ]]; then
    echo "node_modules가 없습니다: ${node_package} (해당 패키지에서 npm ci 필요)" >&2
    exit 2
  fi
done

mtd_validate_init_cache

run_step "저장소 계약 정본" env MTD_TEST_PYTHON="${TEST_PYTHON}" \
  "${ROOT}/scripts/verify-repository-contracts.sh"
run_step "N13 선택 이름 정의" "${TEST_PYTHON}" "${ROOT}/scripts/check-test-selections.py"

run_step "N18 주문 전송 경계·이미지 정책" \
  "${TEST_PYTHON}" "${ROOT}/scripts/check-n18-order-boundaries.py"

run_step "브로커 API 명세 인덱스" \
  "${TEST_PYTHON}" "${ROOT}/scripts/verify-api-spec-index.py" --check

run_step "context-service API 인덱스" \
  "${TEST_PYTHON}" "${ROOT}/scripts/verify-context-api-index.py" --check

run_step "Track 6 env 계약" \
  "${TEST_PYTHON}" "${ROOT}/scripts/verify-env-contracts.py" --check

run_step "Track 9 생성물 드리프트" \
  "${TEST_PYTHON}" "${ROOT}/scripts/check-generated-drift.py"

# 2-2 교차 계약 드리프트: WTS·BT 두 저장소의 ls-coordinator 공유 계약 JSON 이
# 바이트 단위로 같아야 한다. 형제 BT 가 없거나 아직 계약을 싣지 않은 단독
# 포크에서는 파일 부재로 건너뛴다(스크립트가 안내 후 exit 0).
BT_ROOT="${MTD_BT_ROOT:-}"
bt_root_source="explicit"
if [[ -z "${BT_ROOT}" ]]; then
  # 연결된 worktree에서도 WTS 본저장소 옆의 BT를 찾는다.
  git_common_dir="$(git -C "${ROOT}" rev-parse --path-format=absolute --git-common-dir)"
  BT_ROOT="${git_common_dir%/*}/../mytradingdesk-backtest"
  bt_root_source="auto"
fi
if [[ -f "${BT_ROOT}/apps/open-trading-api/contracts/ls-coordinator-shared-contract.json" ]]; then
  run_step "ls-coordinator-shared-contract cross-repo drift" \
    bash "${ROOT}/apps/open-trading-api/scripts/check-ls-coordinator-contract-drift.sh" "${BT_ROOT}"
else
  echo "⏭️ ls-coordinator-shared-contract cross-repo drift: 형제 BT 계약 파일 없음 — 건너뜀"
fi

# 2-3 frontend-shared 전체 교차 드리프트: 구 검사는 4개 파일만 하드코딩해
# strategy/yamlSerializer.test.ts 같은 공유 파일 누락을 놓쳤다. 이제 src 전체와
# tsconfig.json 을 대조한다. 자동 탐색 시 BT 기본 폴더의 고정 HEAD 로 인한
# 오탐을 피하려고 origin/main 이 있으면 그 ref 와 대조한다.
frontend_shared_drift_args=("${BT_ROOT}")
if [[ "${bt_root_source}" == "auto" ]] && git -C "${BT_ROOT}" rev-parse --verify origin/main >/dev/null 2>&1; then
  frontend_shared_drift_args+=("--ref" "origin/main")
fi
run_step "frontend-shared cross-repo drift" \
  bash "${ROOT}/apps/open-trading-api/scripts/check-frontend-shared-drift.sh" "${frontend_shared_drift_args[@]}"

cross_repo_parity_args=("${BT_ROOT}")
if [[ "${bt_root_source}" == "auto" ]] && git -C "${BT_ROOT}" rev-parse --verify origin/main >/dev/null 2>&1; then
  cross_repo_parity_args+=("--ref" "origin/main")
fi
if [[ -d "${BT_ROOT}" ]]; then
  run_step "cross-repo parity (svckit/Rust/shared scripts)" \
    bash "${ROOT}/scripts/check-cross-repo-parity.sh" "${cross_repo_parity_args[@]}"
else
  echo "⏭️ cross-repo parity: 형제 BT 경로 없음 — 건너뜀"
fi

# #146: Go 시험(TestIndexObservationV2RealRustCoreAndGatewayRelay)·tz-matrix·
# test-wts-startup.py 가 각자 core-engine-rust 를 cargo build 하던 것을 한 번으로 줄인다.
# 호출자가 MTD_CORE_BIN 을 넘기면 검증만 하고, 아니면 여기서 한 번 빌드한다.
if [[ -n "${MTD_CORE_BIN:-}" ]]; then
  case "${MTD_CORE_BIN}" in
  /*) ;;
  *) MTD_CORE_BIN="${PWD}/${MTD_CORE_BIN}" ;;
  esac
  if [[ ! -f "${MTD_CORE_BIN}" || ! -x "${MTD_CORE_BIN}" ]]; then
    echo "MTD_CORE_BIN 이 유효한 실행 파일이 아닙니다: ${MTD_CORE_BIN}" >&2
    exit 2
  fi
else
  core_dir="${ROOT}/apps/open-trading-api/core-engine-rust"
  core_target="${CARGO_TARGET_DIR:-target}"
  case "${core_target}" in
  /*) ;;
  *) core_target="${core_dir}/${core_target}" ;;
  esac
  run_in_dir "Core engine binary prebuild (MTD_CORE_BIN)" apps/open-trading-api/core-engine-rust \
    cargo build --offline --locked -j 4 --target-dir "${core_target}" --bin core-engine-rust
  MTD_CORE_BIN="${core_target}/debug/core-engine-rust"
  if [[ ! -f "${MTD_CORE_BIN}" || ! -x "${MTD_CORE_BIN}" ]]; then
    echo "프리빌드 산출물이 없습니다: ${MTD_CORE_BIN}" >&2
    exit 2
  fi
fi
export MTD_CORE_BIN

# 시간대 행렬의 칸별 원출력을 남긴다. 운영 데이터·비밀값이 마운트되는 `data/` 와
# 분리된 검사 전용 숨김 폴더다. `.gitignore` 대상이라 작업트리를 더럽히지 않고,
# /tmp 와 달리 검사 뒤에도 남는다. 실행마다 하위 폴더를 나눠 이전 증거를 덮지 않는다.
prune_old_tz_evidence "${ROOT}/.validation-evidence/tz-matrix"
tz_matrix_evidence="${ROOT}/.validation-evidence/tz-matrix/$(date -u +%Y%m%dT%H%M%SZ)"
mkdir -p "${tz_matrix_evidence}"
echo
echo "TZ 행렬 증거: ${tz_matrix_evidence}"

if [[ "${validation_mode}" == "baseline" ]]; then
  # 검증 모드다 — 기본(진단) 판정은 균일 실패·flaky·미실행·0건에도 exit 0 이라
  # 그대로 쓰면 그 결과가 "모든 검증 통과" 로 확대된다. FAST 범위도 strict 로 본다.
  run_step "시간대 행렬 (FAST strict)" \
    env TZ_MATRIX_EVIDENCE_DIR="${tz_matrix_evidence}" \
    bash "${ROOT}/scripts/tz-matrix-test.sh" --strict
else
  run_step "시간대 행렬 (전체 strict; 컨테이너 Python 포함)" \
    env TZ_MATRIX_EVIDENCE_DIR="${tz_matrix_evidence}" \
    bash "${ROOT}/scripts/tz-matrix-test.sh" all --strict
  run_step "TradingAgents 전체 pytest (제품 이미지·오프라인·읽기전용)" \
    bash "${ROOT}/scripts/container-tradingagents-python.sh" \
    -m pytest -q -o cache_dir=/tmp/pytest-cache tests
fi

shell_tests=(
  "${ROOT}/scripts/tests/upstream-merge-scaffold.test.sh"
  "${ROOT}/scripts/tests/validate-evidence-retention.test.sh"
  "${ROOT}/scripts/tests/ls-coordinator-contract-drift.test.sh"
  "${ROOT}/scripts/tests/frontend-shared-drift.test.sh"
)
for shell_test in "${shell_tests[@]}"; do
  run_step "shell test: ${shell_test##*/}" bash "${shell_test}"
done

python_tests=(
  "${ROOT}/scripts/tests/test_check_public_push.py"
  "${ROOT}/scripts/tests/test_mtd_common.py"
  "${ROOT}/scripts/tests/test_n14_r13_replay.py"
)
for python_test in "${python_tests[@]}"; do
  run_step "python test: ${python_test##*/}" \
    "${TEST_PYTHON}" -m pytest -q -o cache_dir=/tmp/pytest-cache "${python_test}"
done

run_in_dir "Rust tests" apps/open-trading-api/core-engine-rust cargo test --locked -j 4 -- --test-threads=4
run_step "WTS startup policy and state ownership (actual processes)" \
  python3 "${ROOT}/scripts/test-wts-startup.py"
echo
echo "════ Rust clippy warning baseline"
if ! (cd "${ROOT}/apps/open-trading-api/core-engine-rust" && \
  cargo clippy --locked -j 4 --message-format=json > "${validation_tmp}/cargo-clippy.jsonl"); then
  echo "cargo clippy 실행 실패" >&2
  exit 1
fi
"${TEST_PYTHON}" "${ROOT}/scripts/check-validation-warning-baseline.py" \
  --manifest "${BASELINE_MANIFEST}" --tool cargo-clippy \
  --input /dev/stdin < "${validation_tmp}/cargo-clippy.jsonl"

run_step "N17 writer authority 실제 Redis 경계" \
  bash "${ROOT}/scripts/check-writer-authority.sh"

go_modules=(
  apps/open-trading-api/order-guard-go
  apps/open-trading-api/api-gateway-go
  apps/open-trading-api/ls-coordinator
  apps/open-trading-api/ls-market-feed
)
for go_module in "${go_modules[@]}"; do
  run_in_dir "Go tests: ${go_module}" "${go_module}" go test ./...
done

echo
echo "════ TradingAgents Ruff warning baseline"
set +e
(cd "${ROOT}/apps/tradingagents" && \
  "${TEST_PYTHON}" -m ruff check . --output-format=json \
    > "${validation_tmp}/ruff.json")
ruff_status=$?
set -e
if [[ ${ruff_status} -gt 1 ]]; then
  echo "ruff 실행 실패: exit ${ruff_status}" >&2
  exit "${ruff_status}"
fi
"${TEST_PYTHON}" "${ROOT}/scripts/check-validation-warning-baseline.py" \
  --manifest "${BASELINE_MANIFEST}" --tool ruff \
  --input /dev/stdin < "${validation_tmp}/ruff.json"

# STOP5 ⑤: Ruff UP/I 위반은 (파일·규칙·코드 문맥 해시) 단위로 동결하고 baseline 에
# 없는 새 위반만 실패한다. 재생성은 같은 검사기의 --write-baseline. TradingAgents 의
# F/B 기준선(위)은 별도 도구 항목이라 그대로 둔다. baseline·full 공통.
ruff_upi_packages=(
  apps/context-service
  apps/open-trading-api
  apps/tradingagents
)
for ruff_upi_package in "${ruff_upi_packages[@]}"; do
  echo
  echo "════ Ruff UP/I violation baseline: ${ruff_upi_package}"
  ruff_upi_output="${validation_tmp}/ruff-upi-${ruff_upi_package//\//_}.json"
  set +e
  (cd "${ROOT}/${ruff_upi_package}" && \
    "${TEST_PYTHON}" -m ruff check . --select UP,I --output-format=json \
      > "${ruff_upi_output}")
  ruff_upi_status=$?
  set -e
  if [[ ${ruff_upi_status} -gt 1 ]]; then
    echo "ruff --select UP,I 실행 실패 (${ruff_upi_package}): exit ${ruff_upi_status}" >&2
    exit "${ruff_upi_status}"
  fi
  "${TEST_PYTHON}" "${ROOT}/scripts/check-validation-warning-baseline.py" \
    --manifest "${BASELINE_MANIFEST}" --tool ruff-upi \
    --package "${ruff_upi_package}" --source-root "${ROOT}/${ruff_upi_package}" \
    --input /dev/stdin --check < "${ruff_upi_output}"
done

typescript_packages=(
  apps/open-trading-api/frontend-shared
  apps/open-trading-api/strategy_builder/frontend
)
for typescript_package in "${typescript_packages[@]}"; do
  typescript_bin="${ROOT}/${typescript_package}/node_modules/.bin/tsc"
  if [[ ! -x "${typescript_bin}" ]]; then
    echo "TypeScript compiler가 없습니다: ${typescript_bin} (해당 패키지에서 npm ci 필요)" >&2
    exit 2
  fi
  run_in_dir "TypeScript: ${typescript_package}" "${typescript_package}" \
    "${typescript_bin}" --noEmit
done

playwright_bin="${ROOT}/tests/e2e/node_modules/.bin/playwright"
if [[ ! -x "${playwright_bin}" ]]; then
  echo "Playwright runner가 없습니다: ${playwright_bin} (tests/e2e에서 npm ci 필요)" >&2
  exit 2
fi
run_in_dir "TypeScript: tests/e2e test discovery" tests/e2e npm run test -- --list
run_in_dir "strategy_builder frontend tests" \
  apps/open-trading-api/strategy_builder/frontend npm run test

echo
echo "✅ validate-all ${validation_mode}: 모든 검증 통과"
