import "@/test-support/network-isolation";
import test from "node:test";
import assert from "node:assert/strict";
import { decodeMinuteAcquisition } from "./chart-observation";

test("minute acquisition preserves zero-volume raw OHLC and rejects invalid prices and volume", () => {
  const row = { ts: 600, open: 20, high: 1, low: 30, close: 22, volume: 0 };
  const acquisition = { contract: "minute_first_page_v1", state: "finished", acquisition_id: "raw",
    revision: 1, continuation: null, request_generation: 1, api_authority_before: 660,
    deadline_ms: 20_000, provider_calls_total: 1, complete: true, pagination_complete: true, display_rows: [row] };
  assert.equal(decodeMinuteAcquisition(acquisition), acquisition);
  assert.deepEqual(acquisition.display_rows, [row]);
  for (const field of ["open", "high", "low", "close"] as const) {
    for (const value of [0, -1, NaN, Infinity]) {
      assert.throws(() => decodeMinuteAcquisition({ ...acquisition, display_rows: [{ ...row, [field]: value }] }));
    }
  }
  for (const volume of [-1, NaN, Infinity, 1]) {
    assert.throws(() => decodeMinuteAcquisition({ ...acquisition, display_rows: [{ ...row, volume }] }));
  }
  assert.ok(decodeMinuteAcquisition({ ...acquisition, display_rows: [{ ...row, high: 23, low: 19, volume: 1 }] }));
});
