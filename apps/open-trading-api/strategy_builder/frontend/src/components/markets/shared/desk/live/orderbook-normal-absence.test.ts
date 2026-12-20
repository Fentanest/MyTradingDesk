import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { fetchLastDeskOrderbook } from "./orderbook";

const usCtx = { code: "AAPL", session: "regular", timeframe: "D" };
const absentRow = (overrides: Record<string, unknown> = {}) => ({
  stock_code: "AAPL", market: "us", quote_axis: "regular", present: false,
  stale_reason: "last_known_stale_orderbook", query_failed: false,
  ask_prices: null, ask_volumes: null, bid_prices: null, bid_volumes: null,
  total_ask_volume: 0, total_bid_volume: 0, hotime: "", recv_ts: 0,
  axis: "regular", kind: "snapshot", price_date: "", quoted_at: null,
  observed_at: null, durable_at: null, source: "unavailable", display_only: true,
  ...overrides,
});

async function fixture(body: () => unknown, run: () => Promise<void>) {
  const prior = globalThis.fetch;
  globalThis.fetch = async () => Response.json(body());
  try { await run(); } finally { globalThis.fetch = prior; }
}

test("R4-P2-3 휴장 주말 구독 미장 종목의 정상 호가 부재는 실패가 아닌 중립 미제공이다", async () => {
  await fixture(() => ({
    market: "us", quote_axis: "regular", query_failed: false, redis_failed: false,
    orderbooks: [absentRow()],
  }), async () => {
    const patch = await fetchLastDeskOrderbook(usCtx, "us");
    assert.deepEqual(patch.overlay, {});
    assert.match(patch.partialNote ?? "", /아직 관측된 호가/);
  });
  await fixture(() => ({
    market: "us", quote_axis: "regular", query_failed: false, redis_failed: false,
    orderbooks: [absentRow({ stale_reason: "last_known_absent" })],
  }), async () => {
    const patch = await fetchLastDeskOrderbook(usCtx, "us");
    assert.deepEqual(patch.overlay, {});
    assert.match(patch.partialNote ?? "", /아직 관측된 호가/);
  });
});

test("R4-P2-3 실제 조회 실패·서버 오류·마감 호가 실패는 계속 오류로 유지한다", async () => {
  await fixture(() => ({
    market: "us", quote_axis: "regular", query_failed: true, redis_failed: false,
    orderbooks: [absentRow({ query_failed: true })],
  }), async () => {
    await assert.rejects(fetchLastDeskOrderbook(usCtx, "us"), /호가 자료 없음/);
  });
  await fixture(() => ({
    market: "us", quote_axis: "regular", query_failed: false, redis_failed: true,
    orderbooks: [absentRow()],
  }), async () => {
    await assert.rejects(fetchLastDeskOrderbook(usCtx, "us"), /호가 자료 없음/);
  });
  await fixture(() => ({
    market: "us", quote_axis: "regular", query_failed: false, redis_failed: false,
    orderbooks: [absentRow({ stale_reason: "closed_book_failed" })],
  }), async () => {
    await assert.rejects(fetchLastDeskOrderbook(usCtx, "us"), /마감 호가 조회 실패/);
  });
  const prior = globalThis.fetch;
  globalThis.fetch = async () => new Response("server error", { status: 500 });
  try {
    await assert.rejects(fetchLastDeskOrderbook(usCtx, "us"));
  } finally { globalThis.fetch = prior; }
});
