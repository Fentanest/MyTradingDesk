/**
 * 서버 권위 당일 봉 조립 회귀.
 * 실제 수신 틱은 새 분봉을 열되 공식 기간봉은 서버 정책을 따른다.
 * 로컬 날짜나 접속 전 일 단위 값으로 분봉 OHLCV를 꾸미지 않는다.
 */

import "@/test-support/network-isolation";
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

test("A2: 미장 D/W/M/Y는 regular만, 국장 D/W/M/Y는 exact_axis_period만 허용하고 off는 끈다", () => {
  assert.equal(liveSampleGateForPolicy("official_regular_daily", null, "regular"), "full");
  for (const axis of ["daytime", "premarket", "after", null] as const) {
    assert.equal(liveSampleGateForPolicy("official_regular_daily", null, axis), "drop");
  }
  for (const axis of ["J", "NX", "UN"] as const) {
    assert.equal(liveSampleGateForPolicy("exact_axis_period", axis, axis), "full");
    assert.equal(liveSampleGateForPolicy("exact_axis_period", axis, null), "drop");
    assert.equal(liveSampleGateForPolicy("exact_axis_period", null, axis), "drop");
  }
  assert.equal(liveSampleGateForPolicy("exact_axis_period", "J", "NX"), "drop");
  assert.equal(liveSampleGateForPolicy("exact_axis_period", "J", "UN"), "drop");
  assert.equal(liveSampleGateForPolicy("exact_axis_period", "NX", "J"), "drop");
  assert.equal(liveSampleGateForPolicy("exact_axis_period", "NX", "UN"), "drop");
  assert.equal(liveSampleGateForPolicy("exact_axis_period", "UN", "J"), "drop");
  assert.equal(liveSampleGateForPolicy("exact_axis_period", "UN", "NX"), "drop");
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
  const opened = newLiveBar(cur, 1_060, { price: 107, tradeVolume: 12 });
  assert.deepEqual([opened.time, opened.open, opened.high, opened.low, opened.close, opened.volume], [1_060, 107, 107, 107, 107, 12]);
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
  const first = deskLiveTickUpdate({ ...base, held: null, sample: { price: 108, tsSec: 6_065, tradeVolume: 7, axis: "J" } });
  assert.equal(first.kind, "update");
  if (first.kind !== "update") return;
  assert.deepEqual([first.bar.time, first.bar.open, first.bar.high, first.bar.low, first.bar.close, first.bar.volume], [6_060, 108, 108, 108, 108, 7]);
  assert.equal(rows[0].close, 105, "the previous server bar is not rewritten");
  const second = deskLiveTickUpdate({ ...base, held: first.bar, sample: { price: 111, tsSec: 6_070, axis: "J" } });
  assert.equal(second.kind, "update");
  if (second.kind === "update") assert.deepEqual([second.bar.time, second.bar.open, second.bar.high, second.bar.close], [6_060, 108, 111, 111]);
});

test('E-13: new buckets use only received batch trades for OHLCV', async () => {
  const { chartTicksForBatch } = await import('./chart-tick-batch');
  const { deskFormingRender, deskLiveTickUpdate } = await import('./forming-render');
  const frame = (price: number, tradeVolume: number, tradeTs: number) => ({
    code: '005930', price, tradeVolume, tradeTs, ts: (tradeTs + 180) * 1000,
    change: 0, changeRate: 0, accVolume: 99999, open: 777, high: 999, low: 1,
    strength: null, tradeTime: '', axis: 'J' as const, tradingDate: null, priceBasis: 'raw',
  });
  const rows = [bar({time: 5940, finality: 'final'})];
  const render = deskFormingRender({rows, forming: null, timeframe: '3m', theme: 'light', market: 'kr'});
  const base = {rows, render, policy: 'server_authority' as const, candleAxis: 'J' as const,
    deskChart: null, code: '005930', timeframe: '3m', theme: 'light' as const, market: 'kr' as const};
  const apply = (frames: ReturnType<typeof frame>[], held: DeskCandle | null) => {
    const [tick] = chartTicksForBatch(frames, '3m', null, false);
    const result = deskLiveTickUpdate({...base, held, sample: {
      price: tick.price, batchOpen: tick.batchOpen, high: tick.batchHigh, low: tick.batchLow,
      tsSec: tick.ts / 1000, tradeTs: tick.tradeTs, tradeVolume: tick.tradeVolume, accVolume: tick.accVolume, axis: tick.axis,
    }});
    assert.equal(result.kind, 'update');
    if (result.kind !== 'update') throw new Error('missing live bar');
    return result.bar;
  };
  const values = (row: DeskCandle) => [row.time, row.open, row.high, row.low, row.close, row.volume];
  // The pre-bucket trade and daily OHLC/cumulative volume cannot enter this bucket.
  const first = apply([frame(900, 100, 6100), frame(107, 2, 6121), frame(109, 3, 6122), frame(108, 2, 6123)], null);
  assert.deepEqual(values(first), [6120, 107, 109, 107, 108, 7]);
  const second = apply([frame(106, 4, 6124)], first);
  assert.deepEqual(values(second), [6120, 107, 109, 106, 106, 11]);
  const next = apply([frame(113, 5, 6301)], second);
  assert.deepEqual(values(next), [6300, 113, 113, 113, 113, 5]);
  assert.equal(deskLiveTickUpdate({...base, held: next, sample: {
    price: 500, tsSec: 6302, tradeTs: 6125, tradeVolume: 99, axis: 'J',
  }}).kind, 'none', 'a late tick from the previous bucket cannot enter the new live bar');
  const [receiptOnly] = chartTicksForBatch([
    {...frame(900, 100, 6100), tradeTs: null, ts: 6100_000},
    {...frame(107, 2, 6121), tradeTs: null, ts: 6121_000},
  ], '3m', null, false);
  assert.deepEqual([receiptOnly.batchOpen, receiptOnly.batchHigh, receiptOnly.batchLow, receiptOnly.tradeVolume], [107,107,107,2]);
  assert.deepEqual(values(rows[0]), [5940, 100, 110, 90, 105, 1000]);
});

test('R3-2: a late actual trade of the previous cell does not mark the new V0 provider cell traded (KR·US common)', async () => {
  const { deskFormingRender, deskLiveTickUpdate } = await import('./forming-render');
  const { isNoTradeRow } = await import('./minute-display-candles');
  // 2026-11-12 10:01 KST provider forming 1m bar with volume 0; trade at 10:00:59 (qty 3) received 10:01:01.
  const time = Date.parse('2026-11-12T01:01:00Z') / 1000;
  for (const [market, axis] of [['kr', 'J'], ['us', 'regular']] as const) {
    const rows: DeskCandle[] = [bar({ time, open: 100, high: 100, low: 100, close: 100, volume: 0, origin: 'ls', finality: 'forming' })];
    const before = JSON.stringify(rows);
    const result = deskLiveTickUpdate({
      rows, held: null, render: deskFormingRender({ rows, forming: null, timeframe: '1m', theme: 'light', market }),
      policy: 'server_authority', candleAxis: axis, deskChart: null, code: '005930', timeframe: '1m', theme: 'light', market,
      sample: { code: '005930', price: 101, tsSec: time + 1, tradeTs: time - 1, tradeVolume: 3, axis },
    });
    assert.equal(result.kind, 'none', `${market}: the 10:00:59 trade belongs to the 10:00 cell`);
    assert.equal(rows[0].origin, 'ls');
    assert.equal(isNoTradeRow(rows[0]), true);
    assert.equal(JSON.stringify(rows), before, 'official rows unchanged');
    // The same trade inside the 10:01 cell still marks it received without inventing volume.
    const own = deskLiveTickUpdate({
      rows, held: null, render: deskFormingRender({ rows, forming: null, timeframe: '1m', theme: 'light', market }),
      policy: 'server_authority', candleAxis: axis, deskChart: null, code: '005930', timeframe: '1m', theme: 'light', market,
      sample: { code: '005930', price: 101, tsSec: time + 2, tradeTs: time + 1, tradeVolume: 3, axis },
    });
    assert.equal(own.kind, 'update');
    if (own.kind === 'update') { assert.equal(own.bar.volume, 0); assert.equal(isNoTradeRow(own.bar), false); }
  }
});

test('R4-HEADER: a same-cell price-only sample merged onto a V0 provider cell keeps the header dashes (KR·US common)', async () => {
  const { deskFormingRender, deskLiveTickUpdate } = await import('./forming-render');
  const { isNoTradeRow, deskOhlcHeaderText } = await import('./minute-display-candles');
  const time = Date.parse('2026-11-12T01:01:00Z') / 1000;
  const price = (v: number) => `${v}원`;
  for (const [market, axis] of [['kr', 'J'], ['us', 'regular']] as const) {
    const rows: DeskCandle[] = [bar({ time, open: 100, high: 100, low: 100, close: 100, volume: 0, origin: 'ls', finality: 'forming' })];
    // axis=null, no trade time/size: the panel's tick path merges it (price-only) and writes the header from the merged bar.
    const result = deskLiveTickUpdate({
      rows, held: null, render: deskFormingRender({ rows, forming: null, timeframe: '1m', theme: 'light', market }),
      policy: 'server_authority', candleAxis: market === 'kr' ? axis : null, deskChart: null, code: '005930', timeframe: '1m', theme: 'light', market,
      sample: { price: 101, tsSec: time + 20, axis: null },
    });
    assert.equal(result.kind, 'update', `${market}: price-only sample is merged`);
    if (result.kind !== 'update') continue;
    assert.equal(deskOhlcHeaderText(result.bar, isNoTradeRow(result.bar), price), '시 - · 고 - · 저 - · 종 -');
    // A real trade in the same cell is no longer a no-trade row and shows numbers.
    const traded = deskLiveTickUpdate({
      rows, held: null, render: deskFormingRender({ rows, forming: null, timeframe: '1m', theme: 'light', market }),
      policy: 'server_authority', candleAxis: axis, deskChart: null, code: '005930', timeframe: '1m', theme: 'light', market,
      sample: { code: '005930', price: 101, tsSec: time + 2, tradeTs: time + 1, tradeVolume: 3, axis },
    });
    assert.equal(traded.kind, 'update');
    if (traded.kind === 'update') assert.equal(deskOhlcHeaderText(traded.bar, isNoTradeRow(traded.bar), price), '시 100원 · 고 101원 · 저 100원 · 종 101원');
  }
});

test("D580-1: KR D/W/M/Y 동일 축 unsettled 봉은 실시간 OHLC를 갱신하고 W/M/Y 거래량은 보존한다", async () => {
  const { deskFormingRender, deskLiveTickUpdate } = await import("./forming-render");
  for (const axis of ["UN", "NX", "J"] as const) {
    for (const timeframe of ["D", "W", "M", "Y"] as const) {
      const rows = [
        bar({ time: 1_700_000_000, close: 100, volume: 5_000, unsettled: false }),
        bar({ time: 1_700_086_400, open: 100, high: 110, low: 95, close: 105, volume: 50_000, unsettled: true }),
      ];
      const render = deskFormingRender({ rows, forming: null, timeframe, theme: "dark", market: "kr" });
      const res = deskLiveTickUpdate({
        rows,
        held: null,
        render,
        policy: "exact_axis_period",
        candleAxis: axis,
        deskChart: null,
        code: "005930",
        timeframe,
        sample: { price: 115, high: 116, low: 92, tsSec: 1_700_086_500, accVolume: 12_345, axis },
        theme: "dark",
        market: "kr",
      });
      assert.equal(res.kind, "update", `${axis}/${timeframe}`);
      if (res.kind !== "update") continue;
      assert.equal(res.bar.close, 115);
      assert.equal(res.bar.high, 116);
      assert.equal(res.bar.low, 92);
      assert.equal(
        res.bar.volume,
        timeframe === "D" ? 12_345 : 50_000,
        `${axis}/${timeframe}: D만 당일 누적 거래량 교체, W/M/Y는 기간 거래량 보존`,
      );
    }
  }
});

test("D580-2: KR D/W/M/Y 타 축·축 미상 틱은 drop하여 축 혼입 0건을 보장한다", async () => {
  const { deskFormingRender, deskLiveTickUpdate } = await import("./forming-render");
  const mismatches: Array<["J" | "NX" | "UN", "J" | "NX" | "UN" | null]> = [
    ["J", "NX"], ["J", "UN"], ["J", null],
    ["NX", "J"], ["NX", "UN"], ["NX", null],
    ["UN", "J"], ["UN", "NX"], ["UN", null],
  ];
  for (const timeframe of ["D", "W", "M", "Y"] as const) {
    const rows = [bar({ unsettled: true })];
    const render = deskFormingRender({ rows, forming: null, timeframe, theme: "dark", market: "kr" });
    for (const [candleAxis, sampleAxis] of mismatches) {
      const res = deskLiveTickUpdate({
        rows,
        held: null,
        render,
        policy: "exact_axis_period",
        candleAxis,
        deskChart: null,
        code: "005930",
        timeframe,
        sample: { price: 120, high: 120, low: 100, tsSec: 1_700_086_500, accVolume: 9_999, axis: sampleAxis },
        theme: "dark",
        market: "kr",
      });
      assert.equal(res.kind, "none", `${timeframe} ${candleAxis}<-${String(sampleAxis)}`);
    }
  }
});

test("D580-3: KR D/W/M/Y 확정 봉(unsettled !== true)은 skip하여 과거 봉 덧칠 0건을 보장한다", async () => {
  const { deskFormingRender, deskLiveTickUpdate } = await import("./forming-render");
  for (const timeframe of ["D", "W", "M", "Y"] as const) {
    for (const unsettled of [false, undefined] as const) {
      const rows = [bar({ unsettled })];
      const render = deskFormingRender({ rows, forming: null, timeframe, theme: "dark", market: "kr" });
      const res = deskLiveTickUpdate({
        rows,
        held: null,
        render,
        policy: "exact_axis_period",
        candleAxis: "UN",
        deskChart: null,
        code: "005930",
        timeframe,
        sample: { price: 120, high: 120, low: 100, tsSec: 1_700_086_500, accVolume: 9_999, axis: "UN" },
        theme: "dark",
        market: "kr",
      });
      assert.equal(res.kind, "none", `${timeframe} unsettled=${String(unsettled)}`);
    }
  }
});

test("D580-4: US D/W/M/Y official_regular_daily는 regular만 갱신(W/M/Y 거래량 보존)하고 타 세션은 drop한다", async () => {
  const { deskFormingRender, deskLiveTickUpdate } = await import("./forming-render");
  for (const timeframe of ["D", "W", "M", "Y"] as const) {
    const rows = [bar({ open: 100, high: 110, low: 95, close: 105, volume: 80_000, unsettled: true })];
    const render = deskFormingRender({ rows, forming: null, timeframe, theme: "dark", market: "us" });
    const reg = deskLiveTickUpdate({
      rows,
      held: null,
      render,
      policy: "official_regular_daily",
      candleAxis: null,
      deskChart: null,
      code: "AAPL",
      timeframe,
      sample: { price: 118, high: 119, low: 94, tsSec: 1_700_086_500, accVolume: 15_000, axis: "regular" },
      theme: "dark",
      market: "us",
    });
    assert.equal(reg.kind, "update", `US ${timeframe} regular`);
    if (reg.kind === "update") {
      assert.equal(reg.bar.close, 118);
      assert.equal(reg.bar.high, 119);
      assert.equal(reg.bar.low, 94);
      assert.equal(reg.bar.volume, timeframe === "D" ? 15_000 : 80_000);
    }
    for (const axis of ["premarket", "after", "daytime", null] as const) {
      const blocked = deskLiveTickUpdate({
        rows,
        held: null,
        render,
        policy: "official_regular_daily",
        candleAxis: null,
        deskChart: null,
        code: "AAPL",
        timeframe,
        sample: { price: 125, high: 125, low: 90, tsSec: 1_700_086_500, accVolume: 20_000, axis },
        theme: "dark",
        market: "us",
      });
      assert.equal(blocked.kind, "none", `US ${timeframe} ${String(axis)} must drop`);
    }
  }
});
