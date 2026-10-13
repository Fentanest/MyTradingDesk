#!/bin/sh
# Track D: create only the private root and exact mounted domains. Recreating the
# former flat layout or probing old paths would repopulate the retired host root.
set -eu

DATA_ROOT="${DATA_ROOT:-/app/data}"

mkdir -p \
  "${DATA_ROOT}" \
  "${DATA_ROOT}/shared/market-trends" \
  "${DATA_ROOT}/shared/strategies"

exec "$@"
