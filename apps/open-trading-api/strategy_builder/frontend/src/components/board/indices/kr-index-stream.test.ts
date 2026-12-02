import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import {
  MAJOR_INDICES,
  applyKRIndexLiveTick,
  openKRIndexStream,
  parseKRIndexLiveTick,
  realtimeKRIndexStreamUrl,
  type TileSnapshot,
} from "@/lib/boards/indices-data";

const receivedAt = "2026-12-01T00:15:02.123Z";
const httpTile: TileSnapshot = {
  price: 20, change: 3, changePct: 4, quoteSource: "observed", freshness: "stale",
  staleReason: "delayed", unavailableReason: "unavailable",
  dataAsOf: "20261130", chartDataAsOf: "20261130", sparkDailyAsOf: "20261130",
  chartCurrent: false, chartError: "chart", chartFreshness: "stale", chartStaleReason: "delayed chart",
  spark: [19], points: [{ label: "09:15", timestamp: 1795997702, value: 19, open: 19, high: 19, low: 19, close: 19, volume: null }],
};

test("IJ_ updates exactly the three domestic tiles, preserving HTTP evidence and equal values", () => {
  const tiles = new Map(MAJOR_INDICES.map(({ id }) => [id, { ...httpTile }]));
  const overseasIDs = ["spx", "nasdaq", "dji"];
  const overseas = overseasIDs.map(id => tiles.get(id));
  for (const [upcode, id, price] of [["001", "kospi", 3821.25], ["101", "kospi200", 522.42], ["301", "kosdaq", 924.11]] as const) {
    const tick = parseKRIndexLiveTick({ event_kind: "tick", upcode, price, change: "-3.20", change_pct: "-0.08", received_at: receivedAt });
    assert.ok(tick);
    assert.equal(tick.index_id, id);
    const previous = tiles.get(id)!;
    const next = applyKRIndexLiveTick(previous, tick);
    tiles.set(tick.index_id, next);
    assert.deepEqual(next, {
      ...previous, price, change: -3.2, changePct: -0.08,
      quoteSource: "live", freshness: "fresh", unavailableReason: undefined, staleReason: undefined,
    });
    assert.strictEqual(next.points, previous.points);
    assert.strictEqual(next.spark, previous.spark);
    assert.strictEqual(applyKRIndexLiveTick(next, tick), next);
    const priceOnly = parseKRIndexLiveTick({ event_kind: "tick", upcode, price, change: "", change_pct: "NaN" });
    assert.ok(priceOnly);
    assert.strictEqual(applyKRIndexLiveTick(next, priceOnly), next);
  }
  overseasIDs.forEach((id, index) => assert.strictEqual(tiles.get(id), overseas[index]));
});

test("IJ_ requires a supported code and positive price, and never seeds a synthetic chart", () => {
  for (const raw of [
    null,
    { upcode: "001", price: 100 },
    { event_kind: "other", upcode: "001", price: 100 },
    { event_kind: "tick", upcode: "999", price: 100 },
    { event_kind: "tick", upcode: "001", price: 0 },
    { event_kind: "tick", upcode: "001", price: "-1" },
    { event_kind: "tick", upcode: "001", price: "NaN" },
    { event_kind: "tick", upcode: "301", price: Infinity },
  ]) {
    assert.equal(parseKRIndexLiveTick(raw), null);
  }
  const tick = parseKRIndexLiveTick({ event_kind: "tick", upcode: "001", price: "3821.25", received_at: receivedAt });
  assert.ok(tick);
  const seeded = applyKRIndexLiveTick(null, tick);
  assert.equal(seeded.price, 3821.25);
  assert.equal(seeded.dataAsOf, receivedAt);
  assert.equal(seeded.chartDataAsOf, undefined);
  assert.deepEqual(seeded.points, []);
  assert.deepEqual(seeded.spark, []);
  assert.equal(applyKRIndexLiveTick(null, { ...tick, received_at: undefined }).dataAsOf, undefined);
});

test("an old Redis snapshot only seeds an observed tile, and a tick makes it live", () => {
  const snapshot = parseKRIndexLiveTick({
    event_kind: "snapshot", upcode: "001", price: "3810.50", received_at: "2026-11-30T06:30:00Z",
  });
  const tick = parseKRIndexLiveTick({ event_kind: "tick", upcode: "001", price: "3821.25", received_at: receivedAt });
  assert.ok(snapshot);
  assert.ok(tick);
  assert.equal(snapshot.event_kind, "snapshot");
  assert.equal(tick.event_kind, "tick");
  assert.strictEqual(applyKRIndexLiveTick(httpTile, snapshot), httpTile);
  const observed = applyKRIndexLiveTick(null, snapshot);
  assert.deepEqual(observed, {
    price: 3810.5, change: null, changePct: null, dataAsOf: "2026-11-30T06:30:00Z",
    quoteSource: "observed", points: [], spark: [],
  });
  const live = applyKRIndexLiveTick(observed, tick);
  assert.equal(live.price, 3821.25);
  assert.equal(live.quoteSource, "live");
  assert.equal(live.freshness, "fresh");
  assert.strictEqual(applyKRIndexLiveTick(live, snapshot), live);
});

test("opening, errors and reconnect preserve the last observation until a valid index event", t => {
  const sources: FakeEventSource[] = [];
  class FakeEventSource {
    static CLOSED = 2;
    readyState = 1;
    onopen?: () => void;
    onerror?: () => void;
    onIndex?: (event: { data: string }) => void;
    closed = false;
    constructor(readonly url: string, readonly init: EventSourceInit) { sources.push(this); }
    addEventListener(event: string, handler: FakeEventSource["onIndex"]) {
      assert.equal(event, "index");
      this.onIndex = handler;
    }
    close() { this.closed = true; }
  }
  const timers = new Map<number, { reconnect: () => void; delay: number }>();
  let timerID = 0;
  const install = (key: string, value: unknown) => {
    const original = Object.getOwnPropertyDescriptor(globalThis, key);
    Object.defineProperty(globalThis, key, { configurable: true, value });
    t.after(() => {
      if (original) Object.defineProperty(globalThis, key, original);
      else Reflect.deleteProperty(globalThis, key);
    });
  };
  install("window", {
    setTimeout(reconnect: () => void, delay: number) {
      timers.set(++timerID, { reconnect, delay });
      return timerID;
    },
    clearTimeout(id: number) { timers.delete(id); },
  });
  install("EventSource", FakeEventSource);
  let current = httpTile;
  const close = openKRIndexStream(tick => { current = applyKRIndexLiveTick(current, tick); }, { upcodes: ["001", "301"] });
  try {
    const first = sources[0];
    assert.equal(first.url, "http://127.0.0.1:1/api/markets/realtime/index-stream?upcodes=001%2C301");
    assert.equal(new URL(realtimeKRIndexStreamUrl()).search, "");
    assert.equal(first.init.withCredentials, true);
    first.onopen?.();
    assert.strictEqual(current, httpTile);
    first.readyState = FakeEventSource.CLOSED;
    first.onerror?.();
    assert.strictEqual(current, httpTile);
    assert.equal(first.closed, true);
    const [id, retry] = [...timers][0];
    assert.equal(retry.delay, 1_000);
    timers.delete(id);
    retry.reconnect();
    const next = sources[1];
    next.onopen?.();
    next.onIndex?.({ data: "broken" });
    next.onIndex?.({ data: '{"event_kind":"tick","upcode":"001","price":0}' });
    next.onIndex?.({ data: '{"event_kind":"snapshot","upcode":"001","price":3810.50}' });
    assert.strictEqual(current, httpTile);
    next.onIndex?.({ data: '{"event_kind":"tick","upcode":"001","price":3821.25}' });
    assert.equal(current.price, 3821.25);
    assert.equal(current.dataAsOf, httpTile.dataAsOf);
    assert.strictEqual(current.points, httpTile.points);
    next.readyState = FakeEventSource.CLOSED;
    next.onerror?.();
    assert.equal(current.price, 3821.25);
    assert.equal(timers.size, 1);
    close();
    assert.equal(next.closed, true);
    assert.equal(timers.size, 0);
  } finally {
    close();
  }
});
