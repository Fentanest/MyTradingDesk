#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
MTD_TEST_PYTHON="${MTD_TEST_PYTHON:-${REPO_ROOT}/scripts/container-python.sh}"

if [[ ! -x "${MTD_TEST_PYTHON}" ]]; then
  echo "검증용 Python을 찾을 수 없습니다: ${MTD_TEST_PYTHON}" >&2
  echo "MTD_TEST_PYTHON으로 pytest가 설치된 Python 경로를 지정하세요." >&2
  exit 2
fi

cd "${REPO_ROOT}"
if [[ "${MTD_TEST_PYTHON}" == "${REPO_ROOT}/scripts/container-python.sh" ]]; then
    # Populate the cache used by the offline architecture test container.
    for module in api-gateway-go ls-coordinator ls-market-feed; do
        (cd "apps/open-trading-api/${module}" && GOWORK=off go mod download)
    done
fi
"${MTD_TEST_PYTHON}" -m pytest tests/architecture tests/test_migrate_wts_data_ownership.py -q
(cd apps/open-trading-api/backtester && "${MTD_TEST_PYTHON}" -m pytest tests -q)
