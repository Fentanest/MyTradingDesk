import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test, { type TestContext } from "node:test";
import { krDeskLiveAdapter } from "./kr";
import { mergeDeskOrderbook } from "./orderbook";
import type { DeskLiveBookSnapshot } from "./types";

const stream: DeskLiveBookSnapshot = {
  code: "005930", asks: [{ px: 72500, qty: 5 }], bids: [{ px: 72400, qty: 4 }],
  orderbookStrength: 80, tradeStrength: 120, spread: 100,
  syncedAt: "09:48:00", ts: 1792360080000, receivedAt: 1_000,
};
const connection = { connected: true, disconnectNote: null, axis: "UN" as const };
const disconnected = { ...connection, connected: false, disconnectNote: "재연결 중" };

test("OB-AXIS-BADGE stream meta keeps the requested axis before and after REST", () => {
  const initial = mergeDeskOrderbook(stream, {}, connection);
  assert.equal(initial.meta?.axis, "UN");
  assert.equal(initial.meta?.axisNote, null);
  const polled = { asks: stream.asks, bids: stream.bids, orderbookMeta: {
    ...initial.meta!, receivedAt: stream.receivedAt + 1, axis: "UN" as const,
  } };
  const rest = mergeDeskOrderbook(stream, polled, disconnected);
  assert.equal(rest.meta?.receivedAt, polled.orderbookMeta.receivedAt);
  const resumed = mergeDeskOrderbook({ ...stream, receivedAt: stream.receivedAt + 2 }, polled, connection);
  assert.equal(resumed.meta?.receivedAt, stream.receivedAt + 2);
  assert.deepEqual([rest.meta?.axis, resumed.meta?.axis], ["UN", "UN"]);
  assert.equal(resumed.meta?.axisNote, null);
});

/** Actual KR adapters with synthetic SSE/REST and one monotonic browser clock. */
function receiver(t: TestContext) {
  let now = 1_000;
  let restTs = 100;
  const timers = new Map<number, () => void>();
  let timerId = 0;
  class SyntheticSource {
    static latest: SyntheticSource;
    handlers = new Map<string, (event: MessageEvent) => void>();
    constructor() { SyntheticSource.latest = this; }
    addEventListener(name: string, handler: (event: MessageEvent) => void) { this.handlers.set(name, handler); }
    close() {}
  }
  const oldWindow = Object.getOwnPropertyDescriptor(globalThis, "window");
  const oldSource = Object.getOwnPropertyDescriptor(globalThis, "EventSource");
  t.mock.method(performance, "now", () => now);
  t.mock.method(globalThis, "fetch", async (input: Parameters<typeof fetch>[0]) => {
    const path = String(input);
    if (path.includes("/orderbook?")) return Response.json({ market: "kr", quote_axis: "unified", orderbooks: [{
      quote_axis: "unified", price_date: "2026-11-11", quoted_at: "2026-11-11T06:45:41Z", source: "feed_snapshot",
      stock_code: stream.code, present: true, recv_ts: restTs, hotime: "094541",
      ask_prices: [72300], ask_volumes: [9], bid_prices: [72200], bid_volumes: [6],
      total_ask_volume: 9, total_bid_volume: 6,
    }] });
    if (path.includes("/prices?")) return Response.json({ quotes: [] });
    throw new Error(`Unexpected request ${path}`);
  });
  Object.defineProperty(globalThis, "window", { configurable: true, value: {
    localStorage: { getItem: () => null },
    setTimeout(fn: () => void) { const id = ++timerId; timers.set(id, fn); return id; },
    clearTimeout(id: number) { timers.delete(id); },
  } });
  Object.defineProperty(globalThis, "EventSource", { configurable: true, value: SyntheticSource });
  const books: DeskLiveBookSnapshot[] = [];
  const ctx = { code: stream.code, session: "UN", timeframe: "D" };
  const close = krDeskLiveAdapter.openOrderbookStream!(ctx, (book, tradeStrength, syncedAt) => {
    books.push({ ...book, orderbookStrength: 80, tradeStrength, syncedAt, spread: 100 });
  }, () => {});
  t.after(() => {
    close();
    if (oldWindow) Object.defineProperty(globalThis, "window", oldWindow);
    else Reflect.deleteProperty(globalThis, "window");
    if (oldSource) Object.defineProperty(globalThis, "EventSource", oldSource);
    else Reflect.deleteProperty(globalThis, "EventSource");
  });
  return {
    at(value: number) { now = value; },
    sse(recvTs?: number) {
      const receivedAt = now;
      SyntheticSource.latest.handlers.get("orderbook")!({ data: JSON.stringify({
        stock_code: stream.code, axis: "unified", ask_prices: [72500], ask_volumes: [5],
        bid_prices: [72400], bid_volumes: [4], recv_ts: recvTs,
      }) } as MessageEvent);
      // Flush happens later; it must preserve event receipt time.
      now += 200;
      for (const [id, fn] of [...timers]) { timers.delete(id); fn(); }
      const book = books.at(-1)!;
      assert.equal(book.receivedAt, receivedAt);
      return book;
    },
    async rest(recvTs: number) {
      restTs = recvTs;
      const receivedAt = now;
      const polled = (await krDeskLiveAdapter.fetchOrderbook(ctx)).overlay;
      assert.equal(polled.orderbookMeta?.receivedAt, receivedAt);
      assert.equal(polled.orderbookMeta?.ts, recvTs); // Diagnostic source time is preserved.
      return polled;
    },
  };
}

test("OB-AXIS-BADGE-F1 missing recv_ts cannot let an old SSE mask a later REST", async (t) => {
  const r = receiver(t);
  const missing = r.sse();
  r.at(4_000); // More than two seconds after the SSE was received.
  const polled = await r.rest(100);
  const selected = mergeDeskOrderbook(missing, polled, disconnected);
  assert.equal(selected.asks, polled.asks);
  assert.equal(selected.meta?.receivedAt, 4_000);
});

test("OB-AXIS-BADGE-F1 source clock reversal cannot hide a newer SSE", async (t) => {
  const r = receiver(t);
  const polled = await r.rest(9_000);
  r.at(2_000);
  const reversed = r.sse(100);
  const selected = mergeDeskOrderbook(reversed, polled, connection);
  assert.equal(selected.asks, reversed.asks);
  assert.equal(selected.bids, reversed.bids);
  assert.equal(selected.meta?.ts, 100);
});

test("OB-AXIS-BADGE-F1 REST received before the last SSE is not used during a gap", async (t) => {
  const r = receiver(t);
  const oldRest = await r.rest(9_000);
  r.at(2_000);
  const book = r.sse(1_000);
  r.at(5_000);
  const selected = mergeDeskOrderbook(book, oldRest, disconnected);
  assert.equal(selected.asks, book.asks);
  assert.equal(selected.bids, book.bids);
  assert.equal(selected.meta?.connected, false);
  assert.equal(selected.meta?.disconnectNote, disconnected.disconnectNote);
});

test("OB-AXIS-BADGE-F1 REST received after a gap replaces the last SSE", async (t) => {
  const r = receiver(t);
  const book = r.sse(9_000);
  r.at(4_000);
  const polled = await r.rest(100);
  const selected = mergeDeskOrderbook(book, polled, disconnected);
  assert.equal(selected.asks, polled.asks);
  assert.equal(selected.bids, polled.bids);
  assert.equal(selected.meta?.orderbookStrength, polled.orderbookMeta?.orderbookStrength);
  assert.equal(selected.meta?.ts, 100);
});

test("quiet data needs contrary cache evidence, and no first SSE frame remains fallback",()=>{
 const quiet={connected:false,pipeAlive:true,disconnectNote:null};
 const stalled=mergeDeskOrderbook(stream,{},quiet);
 assert.equal(stalled.meta?.dataState,"live");assert.equal(stalled.meta?.connected,true);assert.equal(stalled.meta?.syncedAt,stream.syncedAt);
 const absent=mergeDeskOrderbook(null,{asks:stream.asks,bids:stream.bids,orderbookMeta:{...stalled.meta!,displayOnly:true}},quiet);
 assert.equal(absent.meta?.dataState,"fallback");assert.equal(absent.meta?.connected,false);
 const down=mergeDeskOrderbook(stream,{}, {...quiet,pipeAlive:false});assert.equal(down.meta?.dataState,"fallback");
 const back=mergeDeskOrderbook(stream,{}, {connected:true,pipeAlive:true,disconnectNote:null});assert.equal(back.meta?.dataState,"live");
});
