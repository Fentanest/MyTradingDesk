/**
 * 서버 권위 당일 봉 조립 회귀.
 * 결론: 브라우저 날짜와 첫 틱은 새 봉을 만들 수 없고, 공식 기간봉 overlay 정책은
 * 시장별로 명시돼야 한다. 기각: 로컬 `today`/N개 일봉 재집계/첫 틱 시드.
 */

import assert from "node:assert/strict";
import test from "node:test";
import type { DeskCandle } from "../types";
import {
  displayedCandleFacts,
  liveSampleGateForPolicy,
  mergeLiveSample,
  planLiveBar,
  newLiveBar,
} from "./chart-bar";

const bar = (overrides: Partial<DeskCandle> = {}): DeskCandle => ({
  time: Date.parse("2026-09-03T00:00:00Z") / 1000,
  open: 100,
  high: 110,
  low: 90,
  close: 105,
  volume: 1_000,
  ...overrides,
});

test("A1: 고정 시각 2026-09-03T15:33Z에도 서버 9/3 일봉만 갱신한다", () => {
  const now = Date.parse("2026-09-03T15:33:00Z") / 1000;
  assert.deepEqual(planLiveBar(bar({ unsettled: true }), "D", now), { kind: "update" });
  assert.deepEqual(planLiveBar(bar({ unsettled: false }), "D", now), { kind: "skip" });
});

test("A2: 미장 D는 regular만 갱신하고 KR 기간봉과 US W/M/Y는 끈다", () => {
  assert.equal(liveSampleGateForPolicy("official_regular_daily", null, "regular"), "full");
  for (const axis of ["daytime", "premarket", "after", null] as const) {
    assert.equal(liveSampleGateForPolicy("official_regular_daily", null, axis), "drop");
  }
  for (const axis of ["J", "NX", "UN", "regular"] as const) {
    assert.equal(liveSampleGateForPolicy("off", null, axis), "drop");
  }
});

test("A2: D의 유효 정규장 누적 거래량만 교체하고 W/M/Y는 보존한다", () => {
  const sample = { price: 112, high: 114, low: 101, accVolume: 2_000 };
  assert.equal(mergeLiveSample(bar(), "D", "full", sample).volume, 2_000);
  assert.equal(mergeLiveSample(bar(), "D", "price-only", sample).volume, 1_000);
  for (const period of ["W", "M", "Y"]) {
    assert.equal(mergeLiveSample(bar(), period, "full", sample).volume, 1_000);
  }
});

test("E-13: 마지막 서버 봉 뒤 새 버킷의 실제 틱은 HTTP 폴을 기다리지 않고 새 봉을 연다", () => {
  const cur = bar({ time: 1_000 });
  assert.deepEqual(planLiveBar(cur, "1m", 1_061), { kind: "open", time: 1_060 });
  assert.deepEqual(planLiveBar(cur, "1m", 1_119), { kind: "open", time: 1_060 });
  assert.deepEqual(planLiveBar(cur, "1m", 1_181), { kind: "open", time: 1_180 });
  // 새 봉은 그 틱의 값뿐이다 — 접속 전 구간 OHLC·이전 봉 값을 꾸미지 않는다.
  const opened = newLiveBar(cur, 1_060, { price: 107, high: 109, low: 106, tradeVolume: 12 });
  assert.deepEqual([opened.time, opened.open, opened.high, opened.low, opened.close, opened.volume], [1_060, 107, 109, 106, 107, 12]);
  assert.equal(opened.finality, "forming");
  assert.equal(newLiveBar(cur, 1_060, { price: 107 }).volume, 0);
});

test("N9-1: 서버 forming 분봉만 갱신하고 finality와 coverage를 섞지 않는다", () => {
  const forming = bar({ time: 1_060, finality: "forming", captureCoverage: "partial" });
  assert.deepEqual(planLiveBar(forming, "1m", 1_075), { kind: "update" });
  assert.equal(forming.captureCoverage, "partial", "forming이라고 partial을 complete로 바꾸면 안 된다");

  const closed = bar({ time: 1_060, finality: "final", captureCoverage: "complete" });
  assert.deepEqual(planLiveBar(closed, "1m", 1_075), { kind: "skip" });
  assert.deepEqual(planLiveBar(closed, "1m", 1_121), { kind: "open", time: 1_120 });
});

test("A5: caption 네 사실은 한 표시 배열만 읽는다", () => {
  const rows = [bar({ time: 10 }), bar({ time: 20 }), bar({ time: 30 })];
  assert.deepEqual(displayedCandleFacts(rows), {
    count: 3,
    from: 10,
    to: 30,
    latest: 30,
  });
});

test("E-13: a live tick in a new minute bucket is drawn at once, then merged by later ticks of that bucket", async () => {
  const { deskFormingRender, deskLiveTickUpdate } = await import("./forming-render");
  const last = bar({ time: 6_000, finality: "final", volume: 50 });
  const rows = [last];
  const render = deskFormingRender({ rows, forming: null, timeframe: "1m", theme: "light", market: "kr" });
  const base = { rows, render, policy: "server_authority" as const, candleAxis: "J" as const, deskChart: null, code: "005930",
    timeframe: "1m", theme: "light" as const, market: "kr" as const };
  const first = deskLiveTickUpdate({ ...base, held: null, sample: { price: 108, high: 109, low: 107, tsSec: 6_065, tradeVolume: 7, axis: "J" } });
  assert.equal(first.kind, "update");
  if (first.kind !== "update") return;
  assert.deepEqual([first.bar.time, first.bar.open, first.bar.high, first.bar.low, first.bar.close, first.bar.volume], [6_060, 108, 109, 107, 108, 7]);
  assert.equal(rows[0].close, 105, "the previous server bar is not rewritten");
  const second = deskLiveTickUpdate({ ...base, held: first.bar, sample: { price: 111, tsSec: 6_070, axis: "J" } });
  assert.equal(second.kind, "update");
  if (second.kind === "update") assert.deepEqual([second.bar.time, second.bar.open, second.bar.high, second.bar.close], [6_060, 108, 111, 111]);
});
