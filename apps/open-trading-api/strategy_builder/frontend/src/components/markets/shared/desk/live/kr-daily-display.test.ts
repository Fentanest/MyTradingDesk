import assert from "node:assert/strict";
import test from "node:test";
import { krDailyDisplay } from "./kr-daily-display";
import { deskFormingRender } from "./forming-render";
import type { DeskCandle } from "../types";

const official: DeskCandle = {time:1790899200,open:70000,high:71000,low:69000,close:70500,volume:11501250,
  dailyDisplay:{after_high:72000,after_low:68000,after_close:71500,reason:""}};

// KRX D (2026-10-22): price = regular session, volume = whole trading day.
test("U9 toggle preserves official input and never adds after volume twice", () => {
  const regular=krDailyDisplay([official],"regular")[0];
  const after=krDailyDisplay([official],"after")[0];
  assert.deepEqual(regular,official);
  assert.equal(after.volume,11501250);assert.equal(after.high,72000);assert.equal(after.low,68000);assert.equal(after.close,71500);
  assert.equal(official.close,70500);assert.equal(official.volume,11501250);
  const period={...official,dailyDisplay:undefined};
  assert.deepEqual(krDailyDisplay([period],"after"),[period]);
});
test("regular view keeps the official whole-day volume when after minutes are missing", () => {
  const missing={...official,dailyDisplay:{after_high:null,after_low:null,after_close:null,reason:"provider_query_failed"}};
  const rows=krDailyDisplay([missing],"regular");
  const render=deskFormingRender({rows,timeframe:"D",theme:"light",market:"kr",forming:null});
  assert.equal(render.candles.length,1);assert.equal(render.volumes[0].value,11501250);
});

// R2-G4UI: in the after view a shown row without an after-hours value draws its regular
// candle. That must be announced (counted by reason), not hidden behind newer rows that
// have values; a confirmed no-trade day is not missing.
test("after-view status counts shown rows still drawn with the regular candle", async () => {
  const { krAfterViewStatus } = await import("./kr-daily-display");
  const past: DeskCandle = { ...official, time: official.time - 86400, close: 100, dailyDisplay: undefined };
  const recent: DeskCandle = { ...official, dailyDisplay: { after_high: 150, after_low: 90, after_close: 150, reason: "", query_as_of: "2026-10-02T11:30:00Z" } };
  const quiet: DeskCandle = { ...official, time: official.time + 86400, dailyDisplay: { after_high: null, after_low: null, after_close: null, reason: "장후 거래 없음" } };
  const old: DeskCandle = { ...official, time: official.time - 400 * 86400, dailyDisplay: { after_high: null, after_low: null, after_close: null, reason: "공급자 제공 범위 밖(분봉 보관 1년)" } };
  const status = krAfterViewStatus([old, past, recent, quiet]);
  assert.equal(status.warning, "장후 미반영 2일 · 정규장 값 표시 (불러오는 중 1 · 제공 범위 밖 1)");
  assert.match(status.basis ?? "", /^장후 조회 기준 /);
  assert.equal(krAfterViewStatus([recent, quiet]).warning, null);
  assert.match(krAfterViewStatus([recent], true).warning ?? "", /범위 조회 실패/);
});

test("visible span follows the chart's logical range over the rows", async () => {
  const { krVisibleDateSpan } = await import("./kr-daily-display");
  const rows = [0, 1, 2, 3].map(i => ({ ...official, time: official.time + i * 86400 }));
  assert.deepEqual(krVisibleDateSpan(rows, { from: 1.4, to: 2.2 }), { from: "20261003", to: "20261005" });
  assert.deepEqual(krVisibleDateSpan(rows, { from: -5, to: 99 }), { from: "20261002", to: "20261005" });
  assert.equal(krVisibleDateSpan(rows, null), null);
});

test("the visible span is asked with its own dates and the answer replaces the row display", async (t) => {
  const { getKrDailyDisplayRange } = await import("@/lib/api/market");
  const { mergeKrDailyDisplay } = await import("./kr-daily-display");
  const original = globalThis.fetch;
  t.after(() => { globalThis.fetch = original; });
  let asked: URL | null = null;
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    asked = new URL(String(input));
    return Response.json({ venue: "krx", period: "D", candles: [{ ts: official.time, date: "20261002", o: 1, h: 1, l: 1, c: 1, v: 1, unsettled: false,
      daily_display: { after_high: 72500, after_low: 68000, after_close: 72000, reason: "", query_as_of: "2026-10-02T11:30:00Z", quoted_at: null } }] });
  }) as typeof fetch;
  const fetched = await getKrDailyDisplayRange("005930", "20250514", "20251110");
  const url = asked as URL | null;
  assert.equal(url?.pathname, "/api/markets/realtime/daily-candles/005930");
  assert.deepEqual(Object.fromEntries(url!.searchParams), { market: "J", period: "D", from: "20250514", to: "20251110", daily_display_from: "20250514" });
  const merged = mergeKrDailyDisplay([official], fetched);
  assert.equal(merged[0].dailyDisplay?.after_close, 72000);
  assert.equal(krDailyDisplay(merged, "after")[0].close, 72000);
});
