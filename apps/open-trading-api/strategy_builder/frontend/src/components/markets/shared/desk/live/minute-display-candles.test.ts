import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import type { ChartObservation } from "@/lib/api/chart-observation";
import type { DeskCandle } from "../types";
import { deskFormingRender, deskVisibleBarCount, deskVisibleLogicalRange } from "./forming-render";
import { isNoTradeRow, minuteEstimateTooltip, minuteDisplayArrays } from "./minute-display-candles";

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

test("omitted minutes after a real close are flat display rows; official input stays untouched", () => {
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

test("without a previous real close nothing is minted; no calendar flag gates received rows", () => {
  const real = [row(6000, 100)];
  // No observation: only the received row. Rows before the first real close are never back-filled.
  assert.deepEqual(minuteDisplayArrays(real, null, 1).display.map(r => r.time), [6000]);
  for (const meta of [observation(6000, 6660, false), observation(null), observation(6060)]) {
    const display = minuteDisplayArrays(real, meta, 1).display;
    assert.equal(display[0].time, 6000, "no row before the first received close");
    assert.ok(display.every(r => r.estimate == null || r.close === 100), "estimates only repeat the previous real close");
  }
  // An unconfirmed received row is still a received row.
  assert.deepEqual(minuteDisplayArrays([{ ...real[0], attribution: "unconfirmed" }], null, 1).official.map(r => r.time), [6000]);
  const limited = minuteDisplayArrays(real, observation(6000, 6120), 1);
  assert.deepEqual(limited.display.map(r => r.time), [6000, 6060]);
  // A session whose start was never reached does not back-fill before its first received row.
  const partial = minuteDisplayArrays([row(6300, 100)], observation(null, 6660, false), 1);
  assert.equal(partial.display[0].time, 6300);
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

const flat = (time: number, close: number, volume: number): DeskCandle =>
  ({ ...row(time, close, volume), open: close, high: close, low: close });

test("a provider zero-volume row and an omitted-minute estimate differ in 3m aggregation, indicators and tooltip", () => {
  const base = 7200; // multiple of 180 and 300
  const real: DeskCandle[] = [
    { time: base, open: 10, high: 11, low: 9, close: 10, volume: 1, marketSession: "regular", tradingDate: date, attribution: "confirmed", evidenceState: "final", finality: "final" },
    { ...flat(base + 60, 999, 0), marketSession: "regular", tradingDate: date, attribution: "confirmed", evidenceState: "final" }, // provider zero-volume row
    // base+120 omitted -> display estimate at the previous real close (999)
    { ...flat(base + 180, 40, 0), marketSession: "regular", tradingDate: date, attribution: "confirmed", evidenceState: "final", finality: "final" },
    { ...flat(base + 240, 41, 0), marketSession: "regular", tradingDate: date, attribution: "confirmed", evidenceState: "final", finality: "final" },
  ];
  const obs = observation(base, base + 300);
  obs.sessions[0].window_start = base;
  const { official, display, indicators } = minuteDisplayArrays(real, obs, 3);
  // O/H/L/C come from V>0 raw rows only; the 999 zero-volume row and the estimate never enter them.
  assert.deepEqual(official.map(r => [r.time, r.open, r.high, r.low, r.close, r.volume]), [
    [base, 10, 11, 9, 10, 1],
    [base + 180, 41, 41, 41, 41, 0], // all raw rows V0 -> flat at the last raw close
  ]);
  assert.ok(official.every(r => r.estimate == null));
  const mixed = display[0];
  assert.equal(mixed.estimate, "contains_estimated_minutes");
  assert.equal(mixed.estimatedMinuteCount, 1);
  assert.deepEqual([mixed.open, mixed.high, mixed.low, mixed.close, mixed.volume], [10, 11, 9, 10, 1]);
  const idle = display[1];
  assert.equal(idle.estimate, undefined, "a raw zero-volume bucket is official, not an estimate");
  assert.equal(isNoTradeRow(idle), true);
  assert.equal(minuteEstimateTooltip(idle), "무거래");
  assert.equal(isNoTradeRow(mixed), false);
  assert.equal(indicators.ma5.length, display.length);
});

test("120/240 minute buckets use the same aggregation as the other periods", () => {
  const base = Date.parse("2026-12-01T15:00:00Z") / 1000; // aligned to 240m on the UTC grid
  const rows = Array.from({ length: 5 }, (_, i) => ({ ...flat(base + i * 60, 10 + i, i === 2 ? 0 : 1) }));
  for (const minutes of [120, 240]) {
    const { official } = minuteDisplayArrays(rows, null, minutes);
    const bucket = official.find(r => r.time === Math.floor(base / (minutes * 60)) * minutes * 60)!;
    assert.deepEqual([bucket.open, bucket.high, bucket.low, bucket.close, bucket.volume], [10, 14, 10, 14, 4]);
  }
});

test("provider zero-volume forming rows show '-' while actual tick bars keep their numbers", async () => {
  const provider={...row(6000,100,0),finality:'forming' as const,origin:'history-cache:KIS'};
  assert.equal(isNoTradeRow(provider),true);
  assert.equal(minuteEstimateTooltip(provider),'무거래');
  const {newLiveBar}=await import('./chart-bar');
  const live=newLiveBar(row(5940,90),6000,{price:107,tradeVolume:2});
  assert.equal(isNoTradeRow(live),false);
  assert.equal(minuteEstimateTooltip(live),null);
  assert.equal(live.close,107);
  assert.equal(live.volume,2);
});

test('N-minute finality uses bucket end and keeps a forming constituent', () => {
  const base=7200;
  const rows=Array.from({length:5},(_,i)=>({...flat(base+i*60,10+i,i+1),finality:'final' as 'final'|'forming'}));
  const obs=observation(base,base+330,false);
  obs.sessions[0].window_start=base;
  assert.deepEqual(minuteDisplayArrays(rows,obs,3).official.map(r=>r.finality),['final','forming']);
  assert.deepEqual(minuteDisplayArrays(rows,obs,3,undefined,undefined,base+360).official.map(r=>r.finality),['final','final']);
  rows[4].finality='forming';
  assert.deepEqual(minuteDisplayArrays(rows,obs,3,undefined,undefined,base+360).official.map(r=>r.finality),['final','forming']);
});
