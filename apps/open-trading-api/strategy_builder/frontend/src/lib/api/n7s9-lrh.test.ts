import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";

import { decodePersistenceCoverage } from "./n7s9-lrh";

test("N7S9 LRH persistence metadata keeps extras and types absence/future versions", () => {
  assert.equal(decodePersistenceCoverage(undefined).reason, "old_server_or_not_supported");
  assert.equal(decodePersistenceCoverage({ schema_version: 2 }).reason, "unsupported_version");
  const value = {
    schema_version: 1, scope: "returned_confirmed_history",
    identity: { asset: "equity_kr", market: "kr", venue: "krx", symbol: "005930", timeframe: "D", market_timezone: "Asia/Seoul" },
    requested_range: { from_ts: null, to_ts: null }, evaluated_range: null,
    status: "unavailable", coverage_state: "unavailable", coverage_complete: false,
    reason: "evidence_unavailable", observed_at: null, historical_rows: null, excluded_live_rows: null,
    source_mix: null, missing_buckets: null,
    generation: { snapshot_id: null, calendar: null, slot_contract: null },
    segments: [], rows_sha256: null, truncated: false, extension: { kept: true },
  };
  const decoded = decodePersistenceCoverage(value, { symbol: "005930" });
  assert.equal(decoded.reason, "evidence_unavailable");
  assert.deepEqual(decoded.extension, { kept: true });
  assert.equal(decodePersistenceCoverage(value, { symbol: "000660" }).reason, "identity_mismatch");
});

test("N7S9 H shared fixture has Rust-Go-TS nullable and positive parity", () => {
  const fixture = JSON.parse(readFileSync(resolve(process.cwd(), "../../contracts/fixtures/persistence-coverage-v1.json"), "utf8")) as {
    valid: Record<string, unknown>[]; invalid: Array<{ case: string; patch: Record<string, unknown> }>;
  };
  for (const value of fixture.valid) assert.notEqual(decodePersistenceCoverage(value).reason, "invalid_metadata");
  const positive = fixture.valid[1];
  for (const item of fixture.invalid) {
    const candidate = structuredClone(positive);
    for (const [key, value] of Object.entries(item.patch)) {
      if (value === "__DELETE__") delete candidate[key]; else candidate[key] = value;
    }
    assert.equal(decodePersistenceCoverage(candidate).reason, "invalid_metadata", item.case);
  }
});
