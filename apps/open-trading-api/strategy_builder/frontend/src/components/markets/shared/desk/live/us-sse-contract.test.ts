import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { usDeskLiveAdapter } from "./us";
import type { DeskLiveQuoteFrame } from "./types";

class FakeEventSource {
  static readonly CLOSED = 2;
  static instances: FakeEventSource[] = [];
  readonly listeners = new Map<string, (event: { data: string }) => void>();
  readonly url: string;
  readyState = 1;
  onmessage: ((event: { data: string }) => void) | null = null;
  onerror: (() => void) | null = null;
  onopen: (() => void) | null = null;
  closed = false;

  constructor(url: string) {
    this.url = url;
    FakeEventSource.instances.push(this);
  }

  addEventListener(name: string, handler: (event: { data: string }) => void) {
    this.listeners.set(name, handler);
  }

  emit(name: string, payload: unknown) {
    this.listeners.get(name)?.({ data: JSON.stringify(payload) });
  }

  emitMessage(payload: unknown) {
    this.onmessage?.({ data: JSON.stringify(payload) });
  }

  close() { this.closed = true; }
}

function installSseEnvironment() {
  const oldWindow = Object.getOwnPropertyDescriptor(globalThis, "window");
  const oldSource = Object.getOwnPropertyDescriptor(globalThis, "EventSource");
  const timers = new Map<number, () => void>();
  let nextTimer = 0;
  FakeEventSource.instances = [];
  Object.defineProperty(globalThis, "window", { configurable: true, value: {
    localStorage: { getItem: () => null },
    setTimeout(fn: () => void) {
      const id = ++nextTimer;
      timers.set(id, fn);
      return id;
    },
    clearTimeout(id: number) { timers.delete(id); },
  } });
  Object.defineProperty(globalThis, "EventSource", { configurable: true, value: FakeEventSource });
  return {
    run(delay: number) {
      for (const [id, timer] of [...timers]) {
        timers.delete(id);
        timer();
      }
      assert.ok(delay >= 0);
    },
    restore() {
      if (oldWindow) Object.defineProperty(globalThis, "window", oldWindow);
      else Reflect.deleteProperty(globalThis, "window");
      if (oldSource) Object.defineProperty(globalThis, "EventSource", oldSource);
      else Reflect.deleteProperty(globalThis, "EventSource");
    },
  };
}

const frame = (session_code: string, price: number, seq: number) => ({
  code: "AAPL",
  session_code,
  date: "20261201",
  trade_time: "101000",
  tz: "America/New_York",
  price,
  seq,
  recv_ts: 1,
});

test("US quote SSE sends market=us and canonical session and drops other sessions", () => {
  const env = installSseEnvironment();
  let close: (() => void) | null = null;
  try {
    const frames: DeskLiveQuoteFrame[] = [];
    const snapshots: DeskLiveQuoteFrame[] = [];
    close = usDeskLiveAdapter.openQuoteStream!(
      { code: "AAPL", codes: ["AAPL"], session: "pre", timeframe: "1m" },
      (batch) => frames.push(...batch),
      (error) => assert.fail(error),
      (batch) => snapshots.push(...batch),
      () => {},
    );
    const source = FakeEventSource.instances[0];
    const query = new URL(source.url).searchParams;
    assert.equal(query.get("market"), "us");
    assert.equal(query.get("session"), "premarket");

    source.emitMessage(frame("regular", 999, 1));
    source.emitMessage(frame("unknown", 888, 2));
    source.emitMessage(frame("premarket", 251, 3));
    env.run(200);
    assert.deepEqual(frames.map((item) => item.price), [251]);

    source.emit("snapshot", { code: "AAPL", quote: frame("regular", 700, 4) });
    source.emit("snapshot", { code: "AAPL", quote: frame("premarket", 252, 5) });
    assert.deepEqual(snapshots.map((item) => item.price), [252]);
  } finally {
    close?.();
    env.restore();
  }
});
