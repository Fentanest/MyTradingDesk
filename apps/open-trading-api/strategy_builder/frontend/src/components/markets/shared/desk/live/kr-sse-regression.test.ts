import assert from "node:assert/strict";
import test from "node:test";
import { krDeskLiveAdapter } from "./kr";
import { openDeskInvestorStream } from "./investor";

class NamedEventSource {
  static readonly CLOSED = 2;
  static instances: NamedEventSource[] = [];
  readonly events = new Map<string, (event: MessageEvent) => void>();
  readonly url: string;
  readyState = 1;
  onopen: (() => void) | null = null;
  onmessage: ((event: MessageEvent) => void) | null = null;
  onerror: (() => void) | null = null;
  closed = false;

  constructor(url: string) {
    this.url = url;
    NamedEventSource.instances.push(this);
  }

  addEventListener(name: string, handler: EventListenerOrEventListenerObject) {
    this.events.set(name, handler as (event: MessageEvent) => void);
  }

  emit(name: string, payload: unknown) {
    this.events.get(name)?.({ data: JSON.stringify(payload) } as MessageEvent);
  }

  failClosed() {
    this.readyState = NamedEventSource.CLOSED;
    this.onerror?.();
  }

  close() { this.closed = true; }
}

function installSseEnvironment() {
  const oldWindow = Object.getOwnPropertyDescriptor(globalThis, "window");
  const oldSource = Object.getOwnPropertyDescriptor(globalThis, "EventSource");
  const timers = new Map<number, { delay: number; fn: () => void }>();
  let nextTimer = 0;
  NamedEventSource.instances = [];
  Object.defineProperty(globalThis, "window", { configurable: true, value: {
    localStorage: { getItem: () => null },
    setTimeout(fn: () => void, delay: number) {
      const id = ++nextTimer;
      timers.set(id, { delay, fn });
      return id;
    },
    clearTimeout(id: number) { timers.delete(id); },
  } });
  Object.defineProperty(globalThis, "EventSource", { configurable: true, value: NamedEventSource });
  return {
    timers,
    run(delay: number) {
      const pending = [...timers].filter(([, timer]) => timer.delay === delay);
      for (const [id, timer] of pending) {
        timers.delete(id);
        timer.fn();
      }
    },
    restore() {
      if (oldWindow) Object.defineProperty(globalThis, "window", oldWindow);
      else Reflect.deleteProperty(globalThis, "window");
      if (oldSource) Object.defineProperty(globalThis, "EventSource", oldSource);
      else Reflect.deleteProperty(globalThis, "EventSource");
    },
  };
}

test("investor named event is delivered and CLOSED reconnects until cleanup", () => {
  const env = installSseEnvironment();
  try {
    const snapshots: unknown[] = [];
    const down: string[] = [];
    const close = openDeskInvestorStream("kospi", "krx", (snapshot) => snapshots.push(snapshot), (error) => down.push(error));
    const first = NamedEventSource.instances[0];
    assert.match(first.url, /investor-stream\?market=kospi&venue=krx/);
    assert.equal(first.events.has("investor"), true);
    first.emit("investor", { present: true, market: "kospi", value: 5 });
    first.emit("investor", { present: false, market: "kospi" });
    assert.deepEqual(snapshots, [{ present: true, market: "kospi", value: 5 }]);
    first.failClosed();
    assert.equal(first.closed, true);
    assert.match(down[0], /거절됨/);
    assert.equal([...env.timers.values()].some((timer) => timer.delay === 2000), true);
    env.run(2000);
    assert.equal(NamedEventSource.instances.length, 2);
    NamedEventSource.instances[1].emit("investor", { present: true, value: 6 });
    assert.equal(snapshots.length, 2);
    NamedEventSource.instances[1].failClosed();
    close();
    env.run(2000);
    assert.equal(NamedEventSource.instances.length, 2);
    assert.equal(env.timers.size, 0);
  } finally { env.restore(); }
});

test("KR orderbook named hb/axis/orderbook/tick events, flush and cleanup", () => {
  const env = installSseEnvironment();
  try {
    const books: Array<{ price: number; strength: number | null }> = [];
    const down: string[] = [];
    let alive = 0;
    const close = krDeskLiveAdapter.openOrderbookStream!(
      { code: "005930", session: "NX", timeframe: "1m" },
      (book, strength) => books.push({ price: book.asks.at(-1)?.px ?? 0, strength }),
      (error) => down.push(error),
      () => { alive += 1; },
    );
    const first = NamedEventSource.instances[0];
    assert.match(first.url, /orderbook-stream\?codes=005930&market=NX/);
    assert.deepEqual([...first.events.keys()].sort(), ["auction", "axis", "hb", "orderbook", "tick"]);
    first.emit("hb", {});
    first.emit("axis", { market: "NX" });
    first.emit("tick", { code: "005930", strength: 127 });
    first.emit("orderbook", { stock_code: "005930", ask_prices: [101], ask_volumes: [2], bid_prices: [99], bid_volumes: [3], recv_ts: 1 });
    assert.equal(alive, 4);
    assert.equal(books.length, 0);
    env.run(200);
    assert.deepEqual(books, [{ price: 101, strength: 127 }]);
    first.emit("orderbook", { stock_code: "005930", ask_prices: [102], ask_volumes: [2], bid_prices: [98], bid_volumes: [3] });
    first.failClosed();
    assert.match(down[0], /거절됨/);
    env.run(2000);
    assert.equal(NamedEventSource.instances.length, 2);
    close();
    env.run(200);
    assert.deepEqual(books, [{ price: 101, strength: 127 }]);
    assert.equal(env.timers.size, 0);
    assert.equal(NamedEventSource.instances[1].closed, true);
  } finally { env.restore(); }
});

test("U20 investor curve never opens LS SSE or mixes its frames", () => {
  const env = installSseEnvironment();
  try {
    const patches: unknown[] = [];
    const downs: string[] = [];
    const close = krDeskLiveAdapter.openFlowStream!(
      { code: "005930", session: "NX", timeframe: "1m" },
      (patch) => patches.push(patch), (error) => downs.push(error),
    );
    close();
    assert.equal(NamedEventSource.instances.length, 0);
    assert.deepEqual(patches, []);
    assert.match(downs[0], /60초마다 조회.*NXT\/통합.*미지원/);
    assert.equal(env.timers.size, 0);
  } finally { env.restore(); }
});

test("U10 actual KR stream keeps auction independent and clears on first reconnect error", () => {
  const env = installSseEnvironment();
  try {
    const rows: unknown[] = [];
    const books: unknown[] = [];
    const close = krDeskLiveAdapter.openOrderbookStream!(
      { code: "005930", session: "J", timeframe: "1m" },
      (book) => books.push(book), () => {}, () => {}, (row) => rows.push(row),
    );
    const source = NamedEventSource.instances[0];
    const row = { schema_version: 1, symbol: "005930", venue: "krx", state: "available", reason: null,
      phase: "opening_auction", activation_id: "fixture:7:1:1", source_time: "2026-09-25T08:50:00+09:00", recv_ts: 1,
      expected_price: "72400", expected_volume: "0" };
    source.emit("axis", { bus_venue: "unified", requested_venue: "krx", tick_serving: false, capabilities: ["auction_indication_v1"] });
    source.emit("auction", row);
    assert.deepEqual(rows.at(-1), row);
    source.emit("orderbook", { stock_code: "005930", ask_prices: [72500], ask_volumes: [0], bid_prices: [72400], bid_volumes: [1] });
    env.run(200);
    assert.equal(books.length, 1);
    assert.deepEqual(rows.at(-1), row);
    source.onerror?.();
    assert.equal(rows.at(-1), null);
    source.emit("auction", row);
    assert.equal(rows.at(-1), null);
    close();
  } finally { env.restore(); }
});
