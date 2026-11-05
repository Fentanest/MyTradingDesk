import assert from "node:assert/strict";
import test from "node:test";
import type { ChartObservation } from "@/lib/api/chart-observation";
import type { DeskCandle } from "../types";
import { deskFormingRender, deskVisibleBarCount, deskVisibleLogicalRange } from "./forming-render";
import { minuteEstimateTooltip, minuteDisplayArrays, minuteDisplayGridExact } from "./minute-display-candles";

const date = "2026-09-25";
function row(time: number, close: number, volume = 4): DeskCandle {
  return { time, open: close - 1, high: close + 2, low: close - 2, close, volume,
    marketSession: "regular", tradingDate: date, attribution: "confirmed", evidenceState: "final" };
}
function observation(first: number | null, end = 6660, complete = true): ChartObservation {
  return { contract: "uc2_api_observation_v1", request_generation: 1,
    api_authority_before: end, provider_as_of: null, provider_as_of_reason: "provider_asof_unknown",
    completed_at: end, sessions: [{ session: "regular", trading_date: date,
      window_start: 5880, window_end: end, first_trade_ts: first,
      reached_start: first, reached_end: first == null ? null : first + 60,
      pagination_complete: complete, session_start_reached: complete,
      supply_policy_clear: true, parsing_ok: true, complete, reason: "api_observed",
      api_authority_before: end, request_generation: 1, provider_as_of: null,
      provider_as_of_reason: "provider_asof_unknown", completed_at: end,
      observed_one_minute_count: first == null ? 0 : 1, verified_no_trade_count: 0 }] };
}

test("complete interval fills only after the first actual trade; official input stays untouched", () => {
  const real = [row(6000, 100), row(6180, 103), row(6600, 105)];
  const result = minuteDisplayArrays(real, observation(6000), 1);
  assert.deepEqual(result.official.map(r => r.time), [6000, 6180, 6600]);
  assert.deepEqual(result.display.filter(r => r.estimate).map(r => r.time),
    [6060, 6120, 6240, 6300, 6360, 6420, 6480, 6540]);
  assert.equal(result.display.find(r => r.time === 6060)?.close, 100);
  assert.equal(result.display.find(r => r.time === 6240)?.close, 103);
  assert.equal(result.display.find(r => r.time === 6060)?.volume, 0);
  assert.equal(result.display.some(r => r.time < 6000 || r.time >= 6660), false);
  assert.equal(real.length, 3);
  assert.equal(result.indicators.ma5.length, result.display.length);
  assert.ok(result.display.filter(r => r.estimate).every(r => result.indicators.ma5[result.display.indexOf(r)] == null));
});

test("incomplete, no-trade, missing previous close and out-of-range minutes never mint prices", () => {
  const real = [row(6000, 100)];
  for (const meta of [null, observation(null), observation(6000, 6660, false), observation(6060)]) {
    assert.deepEqual(minuteDisplayArrays(real, meta, 1).display.map(r => r.time), [6000]);
  }
  assert.deepEqual(minuteDisplayArrays([{ ...real[0], attribution: "unconfirmed" }], observation(6000), 1).display.map(r => r.time), [6000]);
  const limited = minuteDisplayArrays(real, observation(6000, 6120), 1);
  assert.deepEqual(limited.display.map(r => r.time), [6000, 6060]);
});

test("5m mixed buckets use real OHLCV; an all-estimated bucket is display only", () => {
  const real = [row(6000, 100, 7), row(6180, 103, 11), row(6600, 105, 13)];
  const { official, display, indicators } = minuteDisplayArrays(real, observation(6000), 5);
  assert.deepEqual(official.map(r => r.time), [6000, 6600]);
  const mixed = display.find(r => r.time === 6000)!;
  assert.equal(mixed.estimate, "contains_estimated_minutes");
  assert.equal(mixed.estimatedMinuteCount, 3);
  assert.deepEqual([mixed.open, mixed.high, mixed.low, mixed.close, mixed.volume], [99, 105, 98, 103, 18]);
  const onlyEstimate = display.find(r => r.time === 6300)!;
  assert.equal(onlyEstimate.estimate, "no_trade_display");
  assert.deepEqual([onlyEstimate.open, onlyEstimate.high, onlyEstimate.low, onlyEstimate.close, onlyEstimate.volume], [103, 103, 103, 103, 0]);
  assert.equal(indicators.ma5[display.indexOf(onlyEstimate)], null);
  assert.match(minuteEstimateTooltip(mixed)!, /표시용 분봉 포함 3분/);
  assert.match(minuteEstimateTooltip(onlyEstimate)!, /표시용 분봉 · 지표에서 제외/);
});

test("display count drives N bars and zoom while inferred slots remain outside indicator input", () => {
  const real = [row(6000, 100), row(6180, 103), row(6600, 105)];
  const { official, display, indicators } = minuteDisplayArrays(real, observation(6000), 1);
  const render = deskFormingRender({ rows: display, indicators, forming: null,
    timeframe: "1m", theme: "light", market: "us" });
  assert.equal(render.total, display.length);
  assert.ok(render.total > official.length);
  const range = deskVisibleLogicalRange(render.total, 5);
  assert.equal(deskVisibleBarCount(range, render.total), 5);
  assert.equal(render.candles.find(r => r.time === 6060)?.borderColor !== undefined, true);
  assert.equal(render.volumes.find(r => r.time === 6060)?.value, 0);
});

test("a conflicting or unconfirmed minute weakens the whole N bar and breaks indicators", () => {
  const rows = Array.from({ length: 25 }, (_, index) => row(6000 + index * 60, 100));
  rows[23] = { ...rows[23], high: 1000, close: 1000, attribution: "unconfirmed",
    attributionReason: "unknown_binding", evidenceState: "conflict", evidenceReason: "conflicting_source" };
  const { official, display, indicators } = minuteDisplayArrays(rows, null, 5);
  assert.equal(official.at(-1)?.high, 1000);
  assert.equal(official.at(-1)?.attribution, "unconfirmed");
  assert.equal(official.at(-1)?.evidenceState, "conflict");
  assert.equal(official.at(-1)?.evidenceReason, "conflicting_source");
  assert.equal(display.at(-1)?.attribution, "unconfirmed");
  assert.equal(indicators.ma5.at(-1), null);
});

test("mixed sessions and a forming constituent never become a confirmed final bucket", () => {
  const rows = [row(6000, 100), row(6060, 101), row(6120, 102), row(6180, 103), row(6240, 104)];
  rows[2] = { ...rows[2], marketSession: "after", finality: "forming", evidenceState: "forming" };
  const { official } = minuteDisplayArrays(rows, null, 5);
  assert.equal(official[0].marketSession, null);
  assert.equal(official[0].attribution, "unconfirmed");
  assert.equal(official[0].evidenceState, "forming");
  assert.equal(official[0].finality, "forming");
});

test("only periods with the server's exact minute grid enter 1m projection", () => {
  for (const minutes of [1, 3, 5, 10, 15, 30, 60]) assert.equal(minuteDisplayGridExact(minutes), true);
  for (const minutes of [120, 240]) {
    assert.equal(minuteDisplayGridExact(minutes), false);
    assert.throws(() => minuteDisplayArrays([row(Date.parse("2026-12-01T15:00:00Z") / 1000, 100)], null, minutes));
  }
});
