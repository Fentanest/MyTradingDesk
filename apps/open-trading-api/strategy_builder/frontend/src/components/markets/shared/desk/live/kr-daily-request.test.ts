import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { sharedKrDailyRequest } from "./kr-daily-request";
import { clearWebSessionCaches } from "@/lib/api/web-session";

type Pending = { url: string; signal: AbortSignal; finish: (status?: number) => void };
function fixture() {
  clearWebSessionCaches();
  const calls: Pending[] = [];
  globalThis.fetch = ((input: RequestInfo | URL, init?: RequestInit) => new Promise<Response>((resolve, reject) => {
    const signal = init?.signal as AbortSignal;
    signal.addEventListener("abort", () => reject(new DOMException("cancelled", "AbortError")), { once: true });
    calls.push({ url: String(input), signal, finish: (status = 200) => resolve(new Response(JSON.stringify({
      source: "history-cache:KIS", venue: "unified", period: "D", candles: [], error: "",
      empty_kind: "cache_unavailable", empty_reason: "일부 데이터 없음",
    }), { status, headers: { "content-type": "application/json" } })) });
  })) as typeof fetch;
  return calls;
}
const tick = () => new Promise(resolve => setImmediate(resolve));

test("same series shares one read; cancelling one consumer preserves the other and partial facts", async () => {
  const calls = fixture();
  const controller = new AbortController();
  const chart = sharedKrDailyRequest("005930", "UN", "D", controller.signal);
  const technical = sharedKrDailyRequest("005930", "UN", "D");
  const cancelled = assert.rejects(chart, { name: "AbortError" });
  await tick(); assert.equal(calls.length, 1);
  controller.abort(); await cancelled;
  assert.equal(calls[0].signal.aborted, false);
  calls[0].finish();
  assert.equal((await technical).empty_reason, "일부 데이터 없음");
  const fresh = sharedKrDailyRequest("005930", "UN", "D");
  await tick(); assert.equal(calls.length, 2);
  calls[1].finish(); await fresh;
});

test("failed and fully cancelled reads are evicted; late cleanup cannot evict a replacement", async () => {
  const calls = fixture();
  const first = sharedKrDailyRequest("005930", "UN", "D");
  const failed = assert.rejects(first); await tick(); calls[0].finish(502); await failed;
  const controller = new AbortController();
  const cancelled = sharedKrDailyRequest("005930", "UN", "D", controller.signal);
  const rejected = assert.rejects(cancelled, { name: "AbortError" });
  await tick(); controller.abort(); await rejected;
  assert.equal(calls[1].signal.aborted, true);
  const retry = sharedKrDailyRequest("005930", "UN", "D");
  const peer = sharedKrDailyRequest("005930", "UN", "D");
  await tick(); assert.equal(calls.length, 3);
  calls[2].finish(); await Promise.all([retry, peer]);
});

test("symbol, exchange and period stay separate; session cache cleanup cancels pending reads", async () => {
  const calls = fixture();
  const reads = [sharedKrDailyRequest("005930", "UN", "D"), sharedKrDailyRequest("000660", "UN", "D"),
    sharedKrDailyRequest("005930", "NX", "D"), sharedKrDailyRequest("005930", "UN", "M")];
  const rejected = reads.map(read => assert.rejects(read, { name: "AbortError" }));
  await tick(); assert.equal(calls.length, 4);
  assert.equal(new Set(calls.map(call => call.url)).size, 4);
  clearWebSessionCaches(); await Promise.all(rejected);
  assert.ok(calls.every(call => call.signal.aborted));
});

test("chart and technical adapter entry points share one daily HTTP request", async () => {
  const { krDeskLiveAdapter } = await import("./kr");
  const original = globalThis.fetch;
  clearWebSessionCaches();
  const calls: string[] = [];
  let release!: () => void;
  const pending = new Promise<void>(resolve => { release = resolve; });
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    const url = String(input);
    if (!url.includes("/daily-candles/")) return new Response("{}", { status: 503 });
    calls.push(url);
    await pending;
    return new Response(JSON.stringify({ source: "history-cache:KIS", venue: "unified", period: "D", error: "",
      candles: Array.from({ length: 40 }, (_, i) => ({ ts: Date.UTC(2025, 0, 1 + i) / 1000,
        o: 100 + i, h: 102 + i, l: 99 + i, c: 101 + i, v: 1000 })) }),
      { headers: { "content-type": "application/json" } });
  }) as typeof fetch;
  const ctx = { code: "005930", session: "UN", timeframe: "D" };
  const both = Promise.all([krDeskLiveAdapter.fetchCandles(ctx), krDeskLiveAdapter.fetchTechnical!(ctx)]);
  try {
    await tick();
    assert.equal(calls.length, 1);
    assert.match(calls[0], /market=UN.*period=D/);
  } finally {
    release();
    try {
      const [chart, technical] = await both;
      assert.equal(chart.overlay?.candles?.length, 40);
      assert.ok(technical);
    } finally {
      clearWebSessionCaches();
      globalThis.fetch = original;
    }
  }
});
