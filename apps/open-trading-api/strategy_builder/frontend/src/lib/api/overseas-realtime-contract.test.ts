import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { getOverseasOrderbookSnapshot, getOverseasRealtimePrices } from "./overseas-market";

test("overseas realtime wrappers send market=us and the server session", async () => {
  const oldFetch = globalThis.fetch;
  const calls: string[] = [];
  globalThis.fetch = async (input) => {
    const url = String(input);
    calls.push(url);
    if (url.includes("/api/markets/realtime/prices")) return Response.json({ quotes: [] });
    if (url.includes("/api/markets/realtime/orderbook")) return Response.json({ orderbooks: [] });
    throw new Error(`Unexpected request ${url}`);
  };
  try {
    await getOverseasRealtimePrices(["AAPL"], { session: "premarket" });
    await getOverseasOrderbookSnapshot("AAPL", undefined, "NAS", { session: "regular" });
    assert.equal(calls.length, 2);
    const prices = new URL(calls[0]);
    assert.equal(prices.searchParams.get("market"), "us");
    assert.equal(prices.searchParams.get("session"), "premarket");
    const book = new URL(calls[1]);
    assert.equal(book.searchParams.get("market"), "us");
    assert.equal(book.searchParams.get("session"), "regular");
  } finally {
    globalThis.fetch = oldFetch;
  }
});
