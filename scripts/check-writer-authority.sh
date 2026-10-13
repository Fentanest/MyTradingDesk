#!/usr/bin/env bash
# N17 writer authority의 실제 Redis 경계 검사다. REDIS_TEST_URL이 없어서
# go test가 skip을 성공으로 돌려줘도 이 게이트는 미확인으로 실패한다.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
result_file="$(mktemp "${TMPDIR:-/tmp}/writer-authority.XXXXXX")"
trap 'rm -f "${result_file}"' EXIT

set +e
(
  cd "${ROOT}/apps/open-trading-api/ls-market-feed"
  go test -p 1 ./... -run '^TestWriterAuthority' -count=1 -v
) >"${result_file}" 2>&1
test_status=$?
set -e

cat "${result_file}"

awk '
  /^[[:space:]]*--- (PASS|FAIL|SKIP): TestWriterAuthority/ {
    result = $2
    sub(/:$/, "", result)
    printf "AUTHORITY_TEST name=%s result=%s\n", $3, result
  }
' "${result_file}"

selected_count="$(awk '/^=== RUN[[:space:]]+TestWriterAuthority/ { count++ } END { print count + 0 }' "${result_file}")"
completed_count="$(awk '/^[[:space:]]*--- (PASS|FAIL|SKIP): TestWriterAuthority/ { count++ } END { print count + 0 }' "${result_file}")"
skip_count="$(awk '/^[[:space:]]*--- SKIP: TestWriterAuthority/ { count++ } END { print count + 0 }' "${result_file}")"

echo "AUTHORITY_SUMMARY selected=${selected_count} completed=${completed_count} skipped=${skip_count} go_test_exit=${test_status}"

if [[ ${test_status} -ne 0 ]]; then
  echo "N17 writer authority 실제 Redis 검사 실패" >&2
  exit "${test_status}"
fi
if [[ ${selected_count} -eq 0 || ${completed_count} -ne ${selected_count} ]]; then
  echo "N17 writer authority 검사 미확인: 선택 0 또는 종결 수 불일치" >&2
  exit 1
fi
if [[ ${skip_count} -ne 0 ]]; then
  if [[ -z "${REDIS_TEST_URL:-}" ]]; then
    echo "N17 writer authority 검사 미확인: REDIS_TEST_URL 미설정, SKIP=${skip_count}" >&2
  else
    echo "N17 writer authority 검사 미확인: SKIP=${skip_count}" >&2
  fi
  exit 1
fi

echo "N17 writer authority 실제 Redis 검사 통과"
