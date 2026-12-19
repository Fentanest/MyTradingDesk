import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { getDeskProductInfo } from "./product-info";

function rawProduct(symbol: string) {
  return {
    market: "kr",
    symbol,
    product_type: "stock",
    product_label: "주식",
    support_status: "supported",
    snapshot_nature: "rest_snapshot",
    fetched_at: "2026-12-19T00:00:00Z",
    source_label: "fixture",
    facts: [],
    components: { status: "empty", items: [] },
    unsupported_fields: [],
    order_supported: true,
  };
}

test("P2-5 concurrent getDeskProductInfo calls share one HTTP GET and one refresh always re-fetches", async (t) => {
  const original = globalThis.fetch;
  t.after(() => { globalThis.fetch = original; });
  let calls = 0;
  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  globalThis.fetch = (async (input) => {
    calls += 1;
    const url = new URL(String(input));
    await gate;
    return Response.json(rawProduct(url.searchParams.get("symbol") ?? ""));
  }) as typeof fetch;
  const first = getDeskProductInfo("kr", "P25DEDUPE");
  const second = getDeskProductInfo("kr", "P25DEDUPE");
  await new Promise<void>((resolve) => setImmediate(resolve));
  assert.equal(calls, 1, "both consumers join the same in-flight GET");
  release();
  const [a, b] = await Promise.all([first, second]);
  assert.equal(a.symbol, "P25DEDUPE");
  assert.equal(b.symbol, "P25DEDUPE");
  assert.equal(calls, 1);
  // short cache: another non-refresh call does not issue a second GET
  await getDeskProductInfo("kr", "P25DEDUPE");
  assert.equal(calls, 1);
  // refresh bypasses the cache and updates it
  const refreshed = await getDeskProductInfo("kr", "P25DEDUPE", { refresh: true });
  assert.equal(refreshed.symbol, "P25DEDUPE");
  assert.equal(calls, 2);
});

test("P2-5 aborting one consumer keeps the shared request alive for the remaining consumer", async (t) => {
  const original = globalThis.fetch;
  t.after(() => { globalThis.fetch = original; });
  let calls = 0;
  let upstreamSignal: AbortSignal | undefined;
  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  globalThis.fetch = (async (_input, init) => {
    calls += 1;
    upstreamSignal = init?.signal ?? undefined;
    await gate;
    return Response.json(rawProduct("P25ABORT"));
  }) as typeof fetch;
  const firstAbort = new AbortController();
  const secondAbort = new AbortController();
  const first = getDeskProductInfo("kr", "P25ABORT", { signal: firstAbort.signal });
  const second = getDeskProductInfo("kr", "P25ABORT", { signal: secondAbort.signal });
  await new Promise<void>((resolve) => setImmediate(resolve));
  assert.equal(calls, 1);
  firstAbort.abort();
  await assert.rejects(first, (error: { name?: string }) => error.name === "AbortError");
  assert.equal(upstreamSignal?.aborted, false, "other consumer still needs the shared request");
  release();
  const product = await second;
  assert.equal(product.symbol, "P25ABORT");
  assert.equal(calls, 1);
  assert.equal(upstreamSignal?.aborted, false);
});
