import "@/test-support/network-isolation";
import test from "node:test";
import assert from "node:assert/strict";
import { usDeskLiveAdapter } from "./us";
import { mergeDeskOrderbook } from "./orderbook";
import type { DeskLiveBookSnapshot } from "./types";

test("US book adapter applies session-scoped pushed prices without REST, reports disconnect and recovers", async (t) => {
  const oldWindow = Object.getOwnPropertyDescriptor(globalThis, "window");
  const oldSource = Object.getOwnPropertyDescriptor(globalThis, "EventSource");
  const timers = new Map<number, () => void>();
  let timerId = 0;
  let requests = 0;
  class Source {
    static CLOSED = 2;
    static latest: Source;
    readyState = 1;
    onerror?: () => void;
    listeners = new Map<string, (e: { data: string }) => void>();
    constructor(readonly url: string) { Source.latest = this; }
    addEventListener(name: string, fn: (e: { data: string }) => void) { this.listeners.set(name, fn); }
    close() { this.readyState = 2; }
    emit(name: string, value: unknown) { this.listeners.get(name)?.({ data: JSON.stringify(value) }); }
  }
  Object.defineProperty(globalThis, "window", { configurable: true, value: {
    localStorage: { getItem: () => null },
    setTimeout(fn: () => void) { const id = ++timerId; timers.set(id, fn); return id; },
    clearTimeout(id: number) { timers.delete(id); },
  } });
  Object.defineProperty(globalThis, "EventSource", { configurable: true, value: Source });
  t.mock.method(globalThis, "fetch", async () => { requests++; return Response.json({}); });
  const books: DeskLiveBookSnapshot[] = [];
  const failures: string[] = [];
  const received: number[] = [];
  const close = usDeskLiveAdapter.openOrderbookStream!(
    { code: "aapl", session: "pre", timeframe: "1m" },
    (book, tradeStrength, syncedAt) => books.push({ ...book, tradeStrength, syncedAt, spread: 1, orderbookStrength: 100 }),
    error => failures.push(error), undefined, undefined, book => received.push(book.asks[0].px),
  );
  t.after(() => {
    close();
    if (oldWindow) Object.defineProperty(globalThis, "window", oldWindow); else Reflect.deleteProperty(globalThis, "window");
    if (oldSource) Object.defineProperty(globalThis, "EventSource", oldSource); else Reflect.deleteProperty(globalThis, "EventSource");
  });
  assert.match(Source.latest.url, /market=us&session=premarket/);
  const frame = { stock_code: "AAPL", session_code: "premarket", date: "20261112", hotime: "080001", tz: "America/New_York", ask_prices: [251], ask_volumes: [7], bid_prices: [250], bid_volumes: [6] };
  const flush = () => { for (const [id, fn] of [...timers]) { timers.delete(id); fn(); } };
  Source.latest.emit("orderbook", { ...frame, session_code: "regular", ask_prices: [999] });
  Source.latest.emit("orderbook", frame);
  assert.deepEqual(received,[251]);assert.equal(books.length,0,"raw receipt precedes render flush");flush();
  Source.latest.emit("orderbook", { ...frame, ask_prices: [252], hotime: "080002" }); flush();
  assert.deepEqual(books.map(b => b.asks[0].px), [251, 252]);
  assert.equal(books[1].syncedAt, "2026-11-12 08:00:02 ET");
  assert.equal(requests, 0);
  Source.latest.onerror?.();
  assert.match(failures[0], /보조 조회/);
  const down = mergeDeskOrderbook(books[1], {}, { connected: false, disconnectNote: failures[0] });
  assert.equal(down.meta?.connected, false);
  assert.equal(down.meta?.syncedAt, "2026-11-12 08:00:02 ET");
  Source.latest.emit("orderbook", { ...frame, ask_prices: [253] }); flush();
  assert.equal(books.at(-1)?.asks[0].px, 253);
  close();
  Source.latest.emit("orderbook", { ...frame, ask_prices: [888] }); flush();
  assert.equal(books.at(-1)?.asks[0].px, 253);
});
