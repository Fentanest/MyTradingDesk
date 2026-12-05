import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { fetchTechnicalPatch, mapTechnicalPatch, requireDeskOrderRows } from "./domain-factories";
import { KR_RULES } from "./market-rules";
import { krDeskLiveAdapter } from "./kr";
import { usDeskLiveAdapter } from "./us";
import { normalizeTrendEntries } from "@/lib/api/trend-recorder";

test("technical uses the full daily window; insufficient data keeps source failure", async () => {
  const candles = Array.from({length: 400}, (_, i) => ({time: i, open: i + 1, high: i + 1, low: i + 1, close: i < 100 ? 1e12 : i + 1, volume: 1}));
  assert.deepEqual(await fetchTechnicalPatch(async () => ({candles}), KR_RULES.fmt), mapTechnicalPatch(candles, KR_RULES.fmt));
  assert.notDeepEqual(mapTechnicalPatch(candles, KR_RULES.fmt), mapTechnicalPatch(candles.slice(-300), KR_RULES.fmt));
  await assert.rejects(fetchTechnicalPatch(async () => ({candles: [], error: "source failure"}), KR_RULES.fmt), /source failure/);
});

test("normalized membership keeps first identity, distinct exchanges and input bytes", () => {
  const rows = [{symbol: " ibm ", exchange: "NYS"}, {symbol: "IBM", exchange: "NYS"}, {symbol: "IBM", exchange: "NAS"}];
  const before = JSON.stringify(rows);
  const result = normalizeTrendEntries(rows, {decode: r => ({...r, symbol: r.symbol.trim().toUpperCase()}),
    key: r => `${r.exchange}|${r.symbol}`, compare: (a, b) => a.exchange.localeCompare(b.exchange)});
  assert.deepEqual(result, [{symbol: "IBM", exchange: "NAS"}, {symbol: "IBM", exchange: "NYS"}]);
  assert.equal(JSON.stringify(rows), before);
});

test("both adapters share batching and disposal, retain market request axes", t => {
  const sources: FakeSource[] = [];
  class FakeSource {
    static CLOSED = 2;
    readyState = 1; onopen?: () => void; onerror?: () => void; onmessage?: (event: {data: string}) => void;
    constructor(public url: string) { sources.push(this); }
    addEventListener() {} close() { this.readyState = 2; }
  }
  t.mock.timers.enable({apis: ["setTimeout"]});
  const window0 = globalThis.window, source0 = globalThis.EventSource;
  globalThis.window = {setTimeout, clearTimeout} as unknown as Window & typeof globalThis;
  globalThis.EventSource = FakeSource as unknown as typeof EventSource;
  // Close every opened stream even when an assertion fails, before the real globals come back.
  const closes: (() => void)[] = [];
  t.after(() => { closes.forEach(close => close()); globalThis.window = window0; globalThis.EventSource = source0; });
  for (const [adapter, code, session] of [[krDeskLiveAdapter, "005930", "NX"], [usDeskLiveAdapter, "AAPL", "regular"]] as const) {
    const batches: unknown[] = [];
    const close = adapter.openQuoteStream!({code, codes: [code, code], session, timeframe: "D"}, frames => batches.push(frames), () => {});
    closes.push(close);
    const source = sources.at(-1)!;
    const url = new URL(source.url, "http://fixture");
    assert.equal(url.searchParams.get("market"), session === "NX" ? "NX" : "us");
    assert.equal(url.searchParams.get("session"), session === "NX" ? null : "regular");
    assert.equal(url.searchParams.get("codes"), code);
    const tick = session === "NX"
      ? { code, price: 1, feed_mode: "nxt" }
      : { code, price: 1, session_code: "regular", date: "20261201", trade_time: "101000", tz: "America/New_York" };
    const send = () => source.onmessage?.({data: JSON.stringify(tick)});
    send(); t.mock.timers.tick(200); assert.equal(batches.length, 1);
    send(); close(); send(); t.mock.timers.tick(200); assert.equal(batches.length, 1);
    assert.equal(source.readyState, 2);
  }
});

test("normalized order read failures preserve partial rows and empty success", () => {
  const error = new Error("failed");
  assert.throws(() => requireDeskOrderRows({rows: null, error}, {rows: null, error}), e => e === error);
  requireDeskOrderRows({rows: [], error: null}, {rows: null, error});
  requireDeskOrderRows({rows: [{}], error}, {rows: null, error});
});
