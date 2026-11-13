import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { ApiError, clearSharedExecutionReads } from "./client";
import { getOrdersAccount } from "./orders";
import { getLastKnownPrices } from "./market";
import { getOverseasBalanceSummary, getOverseasPendingOrders, searchOverseasWatchlistEntries } from "./overseas-market";
import { findOverseasWatchlistEntry, orderExchangeForOverseasMarket } from "../overseas-stocks";

async function fixture(body: unknown, status: number, run: () => Promise<void>) {
  const saved = globalThis.fetch; clearSharedExecutionReads();
  globalThis.fetch = async () => Response.json(body, { status });
  try { await run(); } finally { globalThis.fetch = saved; clearSharedExecutionReads(); }
}

test("SW-P1 D04: overseas transport/business failure rejects; successful empty is zero", async () => {
  for (const status of [502, 200]) {
    await fixture({ rt_cd: "1", msg1: "fixture failure" }, status, async () => {
      await assert.rejects(getOverseasPendingOrders("NASD"));
    });
  }
  await fixture({ rt_cd: "0", output: [] }, 200, async () => {
    const response = await getOverseasPendingOrders("NASD");
    assert.equal(response.supported, true); assert.deepEqual(response.orders, []);
  });
});

test("SW-P1 P8: server exchange wins over seed; Korean and ticker share NASD; partial metadata survives", async () => {
  const stamp = "2026-10-20T14:00:00Z";
  await fixture({ items: [{ symbol: "WMT", name: "월마트", exchange: "NAS" }, { symbol: "AAPL", name: "fixture", exchange: "NYS" }], partial: true, stale: true, master_fetched_at: stamp }, 200, async () => {
    for (const query of ["WMT", "월마트"]) {
      const r = await searchOverseasWatchlistEntries(query);
      const entry = r.entries.find(e => e.symbol === "WMT")!;
      assert.equal(entry.exchange, "NAS"); assert.equal(entry.orderExchange, "NASD");
      assert.equal(orderExchangeForOverseasMarket(entry.exchange), "NASD");
      assert.equal(r.partial, true); assert.equal(r.stale, true); assert.equal(r.master_fetched_at, stamp);
    }
    assert.equal((await searchOverseasWatchlistEntries("AAPL")).entries.find(e => e.symbol === "AAPL")!.exchange, "NYS");
  });
  assert.equal(findOverseasWatchlistEntry("WMT")!.exchange, "NAS");
  await fixture({ items: [], partial: false }, 200, async () => assert.equal((await searchOverseasWatchlistEntries("없는종목")).partial, false));
  await fixture({}, 502, async () => assert.equal((await searchOverseasWatchlistEntries("WMT")).partial, true));
});

test("SW-P1 P2: account 502 keeps previous complete data/time; missing payload rejects; zero stays zero", async () => {
  const data = { deposit: { deposit: null, total_eval: null, eval_amount: 1200 }, holdings: [], cached_at: "2026-10-20T14:00:00Z" };
  await fixture({ status: "error", stale: true, data }, 502, async () => {
    const r = await getOrdersAccount(); assert.equal(r.stale, true); assert.equal(r.cached_at, data.cached_at);
    assert.equal(r.deposit.total_eval, null); assert.equal(r.deposit.eval_amount, 1200);
  });
  await fixture({ status: "error" }, 502, async () => assert.rejects(getOrdersAccount(), ApiError));
  await fixture({ status: "success", data: { ...data, deposit: { deposit: 0, total_eval: 0 } } }, 200, async () => {
    const r = await getOrdersAccount(); assert.equal(r.deposit.total_eval, 0); assert.ok(!r.stale);
  });
});

test("SW-P1 P12: saved price/date survives 502 at close and next date; mismatch rejects", async () => {
  const quote = { kind: "snapshot", market: "kr", symbol: "005930", quote_axis: "krx", price: 100, source: "durable", price_date: "2026-10-20", quoted_at: "2026-10-20T11:00:00Z", observed_at: "2026-10-20T11:00:01Z", durable_at: "2026-10-20T11:00:02Z", stale_reason: "trading_day_elapsed" };
  for (const now of ["2026-10-20T14:00:00Z", "2026-10-20T15:01:00Z"]) {
    const oldNow = Date.now; Date.now = () => Date.parse(now);
    try {
      await fixture({ source: "fixture", market: "kr", quote_axis: "krx", quotes: [quote] }, 502, async () => {
        const r = await getLastKnownPrices(["005930"], "kr", "krx");
        assert.equal(r.status, "error"); assert.equal(r.query_failed, true); assert.deepEqual(r.quotes[0], quote);
      });
    } finally { Date.now = oldNow; }
  }
  await fixture({ source: "fixture", market: "kr", quote_axis: "krx", quotes: [quote] }, 200, async () => {
    assert.ok(!(await getLastKnownPrices(["005930"], "kr", "krx")).query_failed);
  });
  await fixture({ source: "fixture", market: "kr", quote_axis: "nxt", quotes: [quote] }, 502, async () => assert.rejects(getLastKnownPrices(["005930"], "kr", "krx")));
  await fixture({ source: "fixture", market: "kr", quote_axis: "krx", quotes: [{ ...quote, price: null }] }, 502, async () => assert.rejects(getLastKnownPrices(["005930"], "kr", "krx"), ApiError));
});


test("F4 N4: missing overseas summary amounts stay null; supplied zero stays zero", async () => {
  for (const supplied of [false, true]) {
    await fixture({ rt_cd: "0", output1: [{ ovrs_pdno: "AAPL", ovrs_cblc_qty: 1, ...(supplied ? { pchs_avg_pric: 0, now_pric2: "0", ovrs_stck_evlu_amt: 0, frcr_evlu_pfls_amt: 0, evlu_pfls_rt: 0 } : {}) }], output2: supplied ? { tot_evlu_pfls_amt: "0", tot_pftrt: "0", ovrs_rlzt_pfls_amt2: 0, ovrs_rlzt_pfls_amt: 99, frcr_buy_amt_smtl2: "0" } : {} }, 200, async () => {
      const result = await getOverseasBalanceSummary("NASD");
      for (const field of ["avgPrice", "currentPrice", "evalAmount", "profitLoss", "profitRate"] as const) assert.equal(result?.holdings[0][field], supplied ? 0 : null, field);
      for (const field of ["realizedProfitLoss", "totalProfitLoss", "totalBuyAmount", "totalProfitRate"] as const) assert.equal(result?.[field], supplied ? 0 : null, field);
    });
  }
});
