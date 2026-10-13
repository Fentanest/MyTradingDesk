#!/usr/bin/env bash
# Track D 결론: writable state child만 소유권을 맞추고 read-only exact overlay는
# 순회하지 않는다. 데이터 루트 전체 재귀 chown은 toss-exports 경계에서 실패하므로 기각한다.
set -euo pipefail

TARGET_UID="${TRADINGAGENTS_UID:-1000}"
TARGET_GID="${TRADINGAGENTS_GID:-1000}"
TRADING_HOME="${TRADINGAGENTS_DATA_ROOT:-/app/data}"

mkdir -p \
  "${TRADING_HOME}" \
  "${TRADING_HOME}/reports" \
  "${TRADING_HOME}/cache" \
  "${TRADING_HOME}/memory" \
  "${TRADING_HOME}/state"

chown "${TARGET_UID}:${TARGET_GID}" "${TRADING_HOME}"
chown -R "${TARGET_UID}:${TARGET_GID}" \
  "${TRADING_HOME}/reports" \
  "${TRADING_HOME}/cache" \
  "${TRADING_HOME}/memory" \
  "${TRADING_HOME}/state"

exec gosu "${TARGET_UID}:${TARGET_GID}" "$@"
