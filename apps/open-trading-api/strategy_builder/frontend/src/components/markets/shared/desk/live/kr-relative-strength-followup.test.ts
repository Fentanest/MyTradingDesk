import assert from "node:assert/strict";
import test from "node:test";
import { clearWebSessionCaches } from "@/lib/api/web-session";
import { krDeskLiveAdapter } from "./kr";
import { usDeskLiveAdapter } from "./us";
import { loadDeskRelativeStrength, mergeDeskRelativeStrength } from "./relative-strength-source";
import { responseStillCurrent } from "./chart-check";
import type { DeskLiveOverlay, DeskRelativeStrengthPatch } from "./types";

const ctx = { code: "005930", session: "J", timeframe: "D" };
const tick = () => new Promise(resolve => setImmediate(resolve));

test("stock candles/MA return before index; follow-up merges only RS and preserves primary evidence", async t => {
  const original = globalThis.fetch;
  t.after(() => { globalThis.fetch = original; clearWebSessionCaches(); });
  clearWebSessionCaches();
  let finish!: (response: Response) => void;
  const index = new Promise<Response>(resolve => { finish = resolve; });
  const calls: string[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    const url = String(input); calls.push(url);
    if (url.includes("/daily-candles/")) return new Response(JSON.stringify({ source: "history-cache:KIS", venue: "krx", period: "D", error: "",
      empty_reason: "주식 원문 고지", candles: [{ ts: Date.UTC(2026, 9, 30) / 1000, o: 100, h: 110, l: 90, c: 105, v: 10 }] }));
    if (url.includes("/prices")) return new Response(JSON.stringify({ quotes: [{ symbol: "005930", market: "kospi" }] }));
    if (url.includes("inquire-daily-indexchartprice")) return index;
    throw new Error(`unexpected request ${url}`);
  }) as typeof fetch;
  const primary = await krDeskLiveAdapter.fetchCandles(ctx);
  assert.equal(primary.overlay.candles?.length, 1);
  assert.ok(primary.overlay.indicators);
  assert.deepEqual(primary.overlay.rsSeries, []);
  assert.equal(primary.overlay.rsNote, undefined);
  assert.equal(calls.length, 1, "primary cannot start classification/index reads");
  const pending = loadDeskRelativeStrength(krDeskLiveAdapter.fetchRelativeStrength!, ctx, primary.overlay.candles!, 1000, () => true);
  await tick();
  assert.equal(calls.filter(url => url.includes("inquire-daily-indexchartprice")).length, 1);
  finish(new Response(JSON.stringify({ status: "success", data: { output2: [{ stck_bsop_date: "20261030", bstp_nmix_oprc: "100", bstp_nmix_hgpr: "110", bstp_nmix_lwpr: "90", bstp_nmix_prpr: "100", acml_vol: "1" }] } })));
  const rs = await pending;
  assert.equal(rs?.rsSeries.length, 1);
  const applied = mergeDeskRelativeStrength(primary.overlay, rs);
  assert.equal(applied.candles, primary.overlay.candles);
  assert.equal(applied.indicators, primary.overlay.indicators);
  assert.equal(applied.candleAuthority, primary.overlay.candleAuthority);
  assert.equal(applied.candleEvidence, primary.overlay.candleEvidence);
  assert.deepEqual(Object.keys(applied).filter(key => !["rsSeries", "rsNote"].includes(key)), Object.keys(primary.overlay).filter(key => !["rsSeries", "rsNote"].includes(key)));
  assert.match(primary.partialNote!, /주식 원문 고지/);
  assert.equal(calls.filter(url => url.includes("/daily-candles/")).length, 1);
  assert.equal(typeof usDeskLiveAdapter.fetchRelativeStrength, "function");
});

test("index rejection/original deadline preserve candles; stale period result is discarded", async t => {
  const candles = [{ time: 1, open: 100, high: 100, low: 100, close: 100, volume: 1 }];
  const primary: DeskLiveOverlay = { candles, indicators: { ma5: [100] } as DeskLiveOverlay["indicators"], rsSeries: [] };
  let calls = 0;
  const failure = await loadDeskRelativeStrength(async () => { calls++; throw new Error("index"); }, ctx, candles, 100, () => true);
  assert.deepEqual(failure, { rsSeries: [], rsNote: "지수 조회 실패" });
  assert.equal(mergeDeskRelativeStrength(primary, failure).candles, candles);
  await loadDeskRelativeStrength(async () => { calls++; return { rsSeries: [] }; }, ctx, candles, 0, () => true);
  assert.equal(calls, 1, "expired original budget cannot start a new RS request");
  t.mock.timers.enable({ apis: ["setTimeout"] });
  let resolve!: (value: DeskRelativeStrengthPatch) => void;
  const shared = new Promise<DeskRelativeStrengthPatch>(r => { resolve = r; });
  const timed = loadDeskRelativeStrength(async () => shared, ctx, candles, 7, () => true);
  t.mock.timers.tick(7);
  assert.equal((await timed)?.rsNote, "지수 조회 실패");
  resolve({ rsSeries: [{ time: 1, value: 100 }] }); // Shared work can still finish for another consumer.
  assert.equal((await shared).rsSeries.length, 1);
  let finish!: (value: DeskRelativeStrengthPatch) => void;
  const requested = { code: ctx.code, session: ctx.session, generation: 1 };
  let current = { ...requested };
  let period = "D";
  const stale = loadDeskRelativeStrength(async () => new Promise(r => { finish = r; }), ctx, candles, 100,
    () => responseStillCurrent(requested, current, false) && period === ctx.timeframe);
  current = { ...current, generation: 2 }; period = "W";
  finish({ rsSeries: [{ time: 1, value: 100 }] });
  assert.equal(await stale, null);
  assert.equal(mergeDeskRelativeStrength(primary, await stale), primary);
});
