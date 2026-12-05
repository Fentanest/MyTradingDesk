import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import type { SessionAuthority } from "@/lib/api/session-authority";
import { usDeskLiveAdapter } from "./us";

const generation = "a".repeat(64);

function authority(state: "open" | "closed"): SessionAuthority {
  return {
    schema_version: 1,
    market: "us",
    exchange: "NAS",
    state,
    reason: state === "open" ? "session_open" : "calendar_closed",
    as_of: 1,
    valid_until: 30,
    active_session: state === "open" ? "premarket" : null,
    trading_date: "2026-12-04",
    session_start_ts: state === "open" ? 1 : null,
    calendar_state: state === "open" ? "confirmed_open" : "confirmed_closed",
    basis: "confirmed",
    slot_generation: generation,
    calendar_generation: generation,
    authority_generation: generation,
  };
}

const ctx = { code: "AAPL", session: "pre", timeframe: "D", exchange: "NAS" } as const;

function installFetch() {
  const oldFetch = globalThis.fetch;
  const calls: string[] = [];
  globalThis.fetch = async (input) => {
    const url = String(input);
    calls.push(url);
    if (url.includes("/api/symbols/overseas/search")) {
      return Response.json({ items: [{ symbol: "AAPL", exchange: "NAS" }] });
    }
    if (url.includes("/api/markets/watchlists/overseas")) {
      return Response.json({ status: "success", data: { entries: [{ symbol: "AAPL", name: "Apple", exchange: "NAS" }] } });
    }
    if (url.includes("/api/markets/realtime/prices")) return Response.json({ quotes: [] });
    if (url.includes("/api/markets/realtime/orderbook")) {
      if (url.includes("include_stale=true")) {
        return Response.json({
          market: "us", quote_axis: "premarket", orderbooks: [{
            stock_code: "AAPL", quote_axis: "premarket", present: true,
            price_date: "2026-12-04", source: "daily_close",
            ask_prices: [201], ask_volumes: [1], bid_prices: [200], bid_volumes: [1],
            total_ask_volume: 1, total_bid_volume: 1, recv_ts: 1,
            hotime: "160000", date: "20261204", tz: "America/New_York",
          }],
        });
      }
      return Response.json({ orderbooks: [] });
    }
    if (url.includes("/api/overseas-stock/quote/ls-detail")) {
      return Response.json({ fields: { per: 10, eps: 1, w52_high: 200, w52_low: 100 } });
    }
    throw new Error(`Unexpected request ${url}`);
  };
  return {
    calls,
    restore() { globalThis.fetch = oldFetch; },
  };
}

function count(calls: string[], part: string): number {
  return calls.filter((url) => url.includes(part)).length;
}

test("US live REST is skipped unless server authority is open; open sends canonical session", async () => {
  const env = installFetch();
  try {
    const closed = await usDeskLiveAdapter.fetchQuote({ ...ctx, usAuthority: authority("closed") });
    assert.equal(count(env.calls, "/api/markets/realtime/prices"), 0);
    assert.equal(closed.quoteError, undefined);

    env.calls.length = 0;
    const unknown = await usDeskLiveAdapter.fetchQuote({ ...ctx });
    assert.equal(count(env.calls, "/api/markets/realtime/prices"), 0);
    assert.equal(unknown.quoteError, undefined);

    env.calls.length = 0;
    await usDeskLiveAdapter.fetchQuote({ ...ctx, usAuthority: authority("open") });
    const prices = env.calls.filter((url) => url.includes("/api/markets/realtime/prices"));
    assert.equal(prices.length, 1);
    const priceUrl = new URL(prices[0]);
    assert.equal(priceUrl.searchParams.get("market"), "us");
    assert.equal(priceUrl.searchParams.get("session"), "premarket");

    env.calls.length = 0;
    const hero = await usDeskLiveAdapter.fetchHero!({ ...ctx, usAuthority: authority("closed") });
    assert.equal(count(env.calls, "/api/markets/realtime/prices"), 0);
    assert.ok(hero.overlay.hero?.rows.length);

    env.calls.length = 0;
    await usDeskLiveAdapter.fetchHero!({ ...ctx, usAuthority: authority("open") });
    const heroPrices = env.calls.filter((url) => url.includes("/api/markets/realtime/prices"));
    assert.equal(heroPrices.length, 1);
    assert.equal(new URL(heroPrices[0]).searchParams.get("session"), "premarket");

    env.calls.length = 0;
    await usDeskLiveAdapter.fetchOrderbook!({ ...ctx, usAuthority: authority("closed") });
    assert.equal(env.calls.filter((url) => url.includes("/api/markets/realtime/orderbook") && !url.includes("include_stale=true")).length, 0);
    assert.ok(env.calls.some((url) => url.includes("/api/markets/realtime/orderbook") && url.includes("include_stale=true")));

    env.calls.length = 0;
    await usDeskLiveAdapter.fetchOrderbook!({ ...ctx, usAuthority: authority("open") });
    await new Promise((resolve) => setTimeout(resolve, 0));
    const liveBooks = env.calls.filter((url) => url.includes("/api/markets/realtime/orderbook") && !url.includes("include_stale=true"));
    assert.equal(liveBooks.length, 1);
    const bookUrl = new URL(liveBooks[0]);
    assert.equal(bookUrl.searchParams.get("market"), "us");
    assert.equal(bookUrl.searchParams.get("session"), "premarket");
  } finally {
    env.restore();
  }
});
