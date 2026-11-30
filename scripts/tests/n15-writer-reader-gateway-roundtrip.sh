#!/usr/bin/env bash
set -euo pipefail

# W-N15-c producer-to-display contract test.  It deliberately uses one fresh
# Redis container with a random host port; production Redis and compose services
# are never addressed.  The writer creates bars from ticks, the gateway reads
# those Redis rows with its production reader, and Rust performs the N15 receipt
# classification and projection over the live HTTP response.

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
run_root="$(mktemp -d /tmp/mtd-w-n15-c-roundtrip.XXXXXX)"
container="mtd-w-n15-c-redis-$$"
gateway_pid=""

cleanup() {
  touch "$run_root/gateway.stop" 2>/dev/null || true
  if [[ -n "$gateway_pid" ]]; then
    wait "$gateway_pid" 2>/dev/null || true
  fi
  docker rm -f "$container" >/dev/null 2>&1 || true
  rm -rf "$run_root"
}
trap cleanup EXIT

docker run --detach --rm --pull=never \
  --name "$container" \
  --publish 127.0.0.1::6379 \
  redis:7-alpine redis-server --save '' --appendonly no >/dev/null

redis_port=""
for _ in $(seq 1 100); do
  redis_port="$(docker port "$container" 6379/tcp 2>/dev/null | sed -n 's/.*://p' | head -n 1)"
  if [[ -n "$redis_port" ]]; then
    break
  fi
  sleep 0.05
done
if [[ -z "$redis_port" ]]; then
  echo "isolated Redis port was not assigned" >&2
  exit 1
fi

redis_url="redis://127.0.0.1:${redis_port}/15"
export GOCACHE="${GOCACHE:-/tmp/mtd-w-n15-go-cache}"
export CARGO_TARGET_DIR="${CARGO_TARGET_DIR:-/tmp/mtd-w-n15-target}"

(
  cd "$repo_root/apps/open-trading-api/ls-market-feed"
  REDIS_TEST_URL="$redis_url" \
  W_N15_C_AUTHORITY_DIR="$run_root/authority" \
  W_N15_C_RECEIPT_DIR="$run_root/receipt" \
  W_N15_C_METADATA_FILE="$run_root/writer-metadata.json" \
    go test . -run '^TestN15CWriterCreatesAndStoresReceiptBackedBar$' -count=1 -v
)

# Compile the Rust leg first: a cold build would outlast the gateway server's
# 60 s stop timeout while it waits for the Rust client.
(
  cd "$repo_root/apps/open-trading-api/core-engine-rust"
  cargo test --no-run -j 4
)

(
  cd "$repo_root/apps/open-trading-api/api-gateway-go"
  W_N15_C_GATEWAY_ADDRESS_FILE="$run_root/gateway.address" \
  W_N15_C_GATEWAY_STOP_FILE="$run_root/gateway.stop" \
  W_N15_C_REDIS_URL="$redis_url" \
    go test ./handlers -run '^TestN15CGatewayActualRedisServer$' -count=1 -v
) &
gateway_pid=$!

for _ in $(seq 1 1200); do
  if [[ -s "$run_root/gateway.address" ]]; then
    break
  fi
  if ! kill -0 "$gateway_pid" 2>/dev/null; then
    wait "$gateway_pid"
  fi
  sleep 0.05
done
if [[ ! -s "$run_root/gateway.address" ]]; then
  echo "actual Redis gateway did not start" >&2
  exit 1
fi

gateway_url="$(<"$run_root/gateway.address")"
(
  cd "$repo_root/apps/open-trading-api/core-engine-rust"
  W_N15_C_GATEWAY_URL="$gateway_url" \
  W_N15_C_RECEIPT_ROOT="$run_root/receipt" \
  W_N15_C_METADATA_FILE="$run_root/writer-metadata.json" \
  MARKET_CANDLE_BATCH_POLICY_JSON='{"revision":"fixture-e0","max_codes":200,"max_bars":10,"max_body_bytes":8192,"max_response_bytes":8192,"timeout_ms":500,"concurrency":1}' \
    cargo test ls_overseas_chart::label_boundary_tests::n15_c_writer_reader_gateway_projection_roundtrip -- --exact --nocapture
)

touch "$run_root/gateway.stop"
wait "$gateway_pid"
gateway_pid=""
