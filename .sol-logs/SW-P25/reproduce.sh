#!/usr/bin/env bash
# Synthetic-only diagnostic; restores the two product files byte-for-byte.
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT"
LOG="$ROOT/.sol-logs/SW-P25"
INTERPRETER="apps/open-trading-api/core-engine-rust/src/graph_runtime/interpreter.rs"
HISTORY="apps/open-trading-api/core-engine-rust/src/watch_bot/history.rs"
MODE="${1:-baseline}"
[[ "$MODE" == baseline || "$MODE" == mutation ]]
[[ -z "$(git diff HEAD -- "$INTERPRETER" "$HISTORY")" ]] || { echo 'Product inputs must match HEAD.' >&2; exit 2; }
mkdir -p "$LOG/tmp" "$LOG/evidence"
cp "$INTERPRETER" "$LOG/reproduce-interpreter.original"
cp "$HISTORY" "$LOG/reproduce-history.original"
restore() {
  cp "$LOG/reproduce-interpreter.original" "$INTERPRETER"
  cp "$LOG/reproduce-history.original" "$HISTORY"
  rm -f "$LOG/reproduce-interpreter.original" "$LOG/reproduce-history.original"
  rm -rf "$LOG/target"
}
trap restore EXIT
printf '\n#[cfg(test)]\n#[path = "%s/probe.rs"]\nmod sw_p25_probe;\n' "$LOG" >> "$INTERPRETER"
if [[ "$MODE" == mutation ]]; then
  python3 - <<'PY'
from pathlib import Path
p=Path('apps/open-trading-api/core-engine-rust/src/watch_bot/history.rs')
s=p.read_text(); old='.filter(|b| forming || b.state == PeriodState::Closed)'
assert s.count(old)==1
p.write_text(s.replace(old,'.filter(|_| true)'))
PY
fi
export TMPDIR="$LOG/tmp" CARGO_TARGET_DIR="$LOG/target" CARGO_BUILD_JOBS=2
export CARGO_PROFILE_DEV_DEBUG=0 CARGO_PROFILE_TEST_DEBUG=0 LS_COORDINATOR_URL=''
cargo test --offline --manifest-path apps/open-trading-api/core-engine-rust/Cargo.toml \
  graph_runtime::interpreter::sw_p25_probe -- --nocapture
