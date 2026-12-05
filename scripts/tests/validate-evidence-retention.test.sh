#!/usr/bin/env bash
#
# scripts/validate-all.sh 의 TZ 행렬 증거 보존(14일) 계약 시험.
#
# 가짜 .validation-evidence/tz-matrix 아래에 15일 지난 실행 폴더, 13일 지난 실행
# 폴더, 이름 패턴이 다른 폴더를 만들고 prune_old_tz_evidence 가 첫 번째만 지우는지
# 확인한다. 심볼릭 링크 대상과 고정 경로 밖은 건드리지 않아야 한다.
#
# 실행: bash scripts/tests/validate-evidence-retention.test.sh
#
set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
SCRIPT="${REPO_ROOT}/scripts/validate-all.sh"
[[ -f "$SCRIPT" ]] || { echo "validate-all.sh 를 찾을 수 없습니다: ${SCRIPT}" >&2; exit 2; }

TMPROOT="$(mktemp -d "${TMPDIR:-/tmp}/validate-evidence-retention.XXXXXX")"
trap 'rm -rf "$TMPROOT"' EXIT

PASS=0
FAIL=0

pass() { PASS=$((PASS + 1)); echo "  ok   - $1"; }
fail() { FAIL=$((FAIL + 1)); echo "  FAIL - $1"; [[ $# -gt 1 ]] && printf '         %s\n' "$2"; }
assert_exists() { if [[ -e "$2" ]]; then pass "$1"; else fail "$1" "없음: $2"; fi; }
assert_absent() { if [[ ! -e "$2" ]]; then pass "$1"; else fail "$1" "남음: $2"; fi; }

base="${TMPROOT}/.validation-evidence/tz-matrix"
mkdir -p "$base"

old="${base}/20200101T000000Z"
mkdir -p "$old"
touch -d '15 days ago' "$old"

recent="${base}/20261201T000000Z"
mkdir -p "$recent"
touch -d '13 days ago' "$recent"

mismatch="${base}/keep-me"
mkdir -p "$mismatch"
touch -d '15 days ago' "$mismatch"

outside="${TMPROOT}/outside"
mkdir -p "$outside"
printf 'keep\n' > "$outside/keep.txt"
ln -s "$outside" "${base}/20200103T000000Z"
touch -h -d '15 days ago' "${base}/20200103T000000Z" 2>/dev/null || true

sibling="${TMPROOT}/.validation-evidence/other/20200101T000000Z"
mkdir -p "$sibling"
touch -d '15 days ago' "$sibling"

# 함수만 source 해서 실제 prune 구현을 시험한다.
bash -c 'set -euo pipefail; source "$1"; prune_old_tz_evidence "$2"' _ "$SCRIPT" "$base"

assert_absent "15일 지난 실행 폴더는 삭제" "$old"
assert_exists "13일 지난 실행 폴더는 보존" "$recent"
assert_exists "이름 패턴이 다른 폴더는 보존" "$mismatch"
assert_exists "심볼릭 링크 대상은 보존" "$outside/keep.txt"
assert_exists "고정 경로 밖 폴더는 보존" "$sibling"

echo
echo "통과 ${PASS} / 실패 ${FAIL}"
(( FAIL == 0 )) || exit 1
