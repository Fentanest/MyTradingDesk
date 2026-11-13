import "@/test-support/network-isolation";
import test from "node:test";
import assert from "node:assert/strict";
import { ApiError, clearSharedExecutionReads } from "@/lib/api/client";
import { getBalance } from "@/lib/api/account";
import { getOverseasBalanceSummary, getOverseasPendingOrders } from "@/lib/api/overseas-market";
import { decodeLastKnownPrices } from "@/lib/api/market";
import { mergeOrderNotice, mergeRetainedOrders } from "./useDeskLiveData";
import { createQuoteOnlyStore } from "./useQuoteOnlyStream";
import { loadUsWatchlist, orderExchangeOf, usDeskLiveAdapter } from "./us";
import { krDeskLiveAdapter } from "./kr";
import type { DeskOrder } from "../types";
import type { DeskLiveQuoteSnapshot, DeskOrderNotice } from "./types";

async function fixture(body: (url: string) => unknown, status: number, run: () => Promise<void>) {
  const saved = globalThis.fetch; clearSharedExecutionReads();
  globalThis.fetch = async input => Response.json(body(String(input)), { status });
  try { await run(); } finally { globalThis.fetch = saved; clearSharedExecutionReads(); }
}
const stamp = "2026-10-20T06:30:00Z";
const order: DeskOrder = { orderNo: "7", orderDate: "20261020", code: "AAPL", time: "10:00:00", side: "매수", priceType: "지정가", price: 10, qty: 3, openQty: 2, status: "부분체결" };

test("F1 order identity: missing/other date notice cannot alter history; exact match updates remaining quantity", () => {
  const notice: DeskOrderNotice = { orderNo: "7", code: "AAPL", name: "애플", side: "매수", fillQty: 1, fillPrice: 10, fillTime: "10:01:00", orderQty: 3, isFill: true, isRejected: false, isAccepted: false };
  for (const orderDate of [undefined, "20261021"]) {
    const rows = mergeOrderNotice([order], { ...notice, orderDate });
    assert.equal(rows.length, 2); assert.equal(rows[1].openQty, 2);
  }
  assert.equal(mergeOrderNotice([order], { ...notice, orderDate: order.orderDate })[0].openQty, 1);
  assert.equal(mergeOrderNotice([order], { ...notice, orderDate: order.orderDate, code: "IBM" }).length, 2);
  assert.equal(mergeRetainedOrders([order], []).length, 1);
  const undated = { ...order, orderDate: undefined };
  assert.equal(mergeRetainedOrders([undated], [undated]).length, 1);
  assert.deepEqual(mergeRetainedOrders([order], [{ ...order, openQty: 0 }]), [{ ...order, openQty: 0 }]);
});

test("F1 orders: stale 502 and partial 200 preserve rows/date/time; unsupported differs from failure and empty success", async () => {
  const body = { rt_cd: "0", output: [{ odno: "7", pdno: "AAPL", ord_dt: "20261020" }], cached_at: stamp };
  await fixture(() => ({ ...body, stale: true, status: "error" }), 502, async () => {
    const result = await getOverseasPendingOrders("NASD");
    assert.equal(result.queryFailed, true); assert.equal(result.cachedAt, stamp); assert.equal(result.orders[0].orderDate, "20261020");
  });
  await fixture(() => ({ ...body, partial: true }), 200, async () => assert.equal((await getOverseasPendingOrders("NASD")).partial, true));
  await fixture(() => ({ rt_cd: "0", output: [] }), 200, async () => {
    const r = await getOverseasPendingOrders("NASD"); assert.equal(r.queryFailed, false); assert.deepEqual(r.orders, []);
  });
  await fixture(() => ({ rt_cd: "1", msg1: "모의투자 TR 이 아닙니다" }), 200, async () => assert.equal((await getOverseasPendingOrders("NASD")).supported, false));
  await fixture(() => ({ status: "error" }), 502, async () => assert.rejects(getOverseasPendingOrders("NASD"), ApiError));
});

test("F1 balance: stale 502 preserves null cash, partial subtotal and original time; confirmed zero stays zero", async () => {
  const data = { deposit: null, total_eval: null, eval_amount: 1200, cached_at: stamp };
  await fixture(() => ({ status: "error", stale: true, data }), 502, async () => {
    const r = await getBalance(); assert.equal(r.data?.deposit, null); assert.equal(r.data?.eval_amount, 1200); assert.equal(r.data?.cached_at, stamp); assert.equal(r.stale, true);
  });
  const overseas = { rt_cd: "0", output1: [], output2: { cash_amount: null, total_eval: 1200, valuation_status: "partial" }, cached_at: stamp };
  await fixture(() => ({ ...overseas, status: "error", stale: true }), 502, async () => {
    const r = await getOverseasBalanceSummary("NASD"); assert.equal(r?.cashAmount, null); assert.equal(r?.totalEvaluation, null); assert.equal(r?.cachedAt, stamp); assert.equal(r?.stale, true);
  });
  await fixture(() => ({ ...overseas, output2: { cash_amount: 0, total_eval: 0, valuation_status: "complete" } }), 200, async () => {
    const r = await getOverseasBalanceSummary("NASD"); assert.equal(r?.cashAmount, 0); assert.equal(r?.totalEvaluation, 0); assert.equal(r?.totalEvaluationStatus, "complete");
  });
  await fixture(() => ({ status: "error", stale: true }), 502, async () => assert.rejects(getOverseasBalanceSummary("NASD"), ApiError));
});

test("F1 KR consumer: cached_at and original venue survive mapping including empty venue", async () => {
  const account = { deposit: { deposit: null, total_eval: null, eval_amount: 1200, purchase_amount: 1000, profit_loss: 200 }, holdings: [], cached_at: stamp, provider: "toss" };
  await fixture(url => url.includes("/info") ? { status: "success", data: { provider: "toss" } } : { status: "success", data: account }, 200, async () => {
    const result = await krDeskLiveAdapter.fetchAccount!({ code: "009150", session: "J", timeframe: "D" });
    assert.equal(result.overlay.account?.cachedAt, stamp); assert.equal(result.overlay.account?.totalEval, null); assert.equal(result.overlay.account?.cash, null);
  });
  for (const venue of ["NXT", ""]) {
    await fixture(url => ({ status: "success", data: { orders: url.includes("pending") ? [{ order_no: "7", stock_code: "009150", order_qty: 3, unfilled_qty: 2, order_price: 10, order_type: "매수", order_time: "100000", venue }] : [] } }), 200, async () => {
      const result = await krDeskLiveAdapter.fetchOrders!({ code: "009150", session: "J", timeframe: "D" });
      assert.equal(result.overlay.orders?.[0].orderVenue, venue);
    });
  }
});

test("F1 WMT master overrides saved exchange and partial order read keeps failure status", async () => {
  await fixture(url => url.includes("symbols/overseas") ? { items: [{ symbol: "WMT", exchange: "NAS" }] } : url.includes("inquire-nccs") ? { rt_cd: "0", output: [], partial: true } : { rt_cd: "0", output: [] }, 200, async () => {
    assert.equal(await orderExchangeOf("WMT"), "NASD");
    const patch = await usDeskLiveAdapter.fetchOrders!({ code: "WMT", session: "regular", timeframe: "D" });
    assert.equal(patch.retainOrders, true); assert.equal(patch.overlay.orderMeta?.pendingStatus?.phase, "failed");
  });
  await fixture(() => ({ items: [{ symbol: "IBM", exchange: "NYS" }] }), 200, async () => {
    assert.equal(await orderExchangeOf("IBM"), "NYSE"); assert.equal(await orderExchangeOf("WMT"), null);
  });
});

test("F1 prices: success HTTP failure flags survive; membership/session changes retain the last US display rate", () => {
  const base = { source: "fixture", market: "us", quote_axis: "regular", quotes: [] };
  assert.equal(decodeLastKnownPrices({ ...base, query_failed: true }).query_failed, true);
  assert.equal(decodeLastKnownPrices({ ...base, status: "error" }).status, "error");
  assert.equal(decodeLastKnownPrices(base).query_failed, undefined);
  const store = createQuoteOnlyStore(); const key = "us:regular:open:2026-10-20:AAPL";
  store.reset(key);
  const q: DeskLiveQuoteSnapshot = { kind: "snapshot", code: "AAPL", price: 100, change: 1, changeRate: 1, strength: null, tradingDate: "2026-10-20", tradeTime: "10:00:00", ts: 0, axis: "regular", priceDate: "2026-10-20", quotedAt: 1, observedAt: null, source: "durable", staleReason: "", durableAt: null };
  store.applySnapshots([q], "regular", "open", key);
  store.reset(key + ",IBM"); assert.equal(store.getSnapshot().byCode.AAPL.changeRate, 1);
  store.applySnapshots([{ ...q, changeRate: null, change: null, quotedAt: 2 }], "regular", "open", key + ",IBM");
  assert.equal(store.getSnapshot().byCode.AAPL.changeRate, 1);
  store.reset("us:after:open:2026-10-20:AAPL"); assert.equal(store.getSnapshot().byCode.AAPL.changeRate, 1);
});


test("F1 initial panel reads share list retrieval; one aborted consumer cannot fail the others", async () => {
  const saved = globalThis.fetch; let count = 0; let resolve!: (response: Response) => void;
  globalThis.fetch = async () => { count++; return new Promise<Response>(yes => { resolve = yes; }); };
  try {
    const abort = new AbortController();
    const quote = loadUsWatchlist(); const chart = loadUsWatchlist(); const cancelled = loadUsWatchlist(abort.signal);
    const rejected = assert.rejects(cancelled); abort.abort();
    resolve(Response.json({ status: "success", data: { entries: [{ symbol: "AAPL", name: "Apple", exchange: "NAS" }] } }));
    const [a, b] = await Promise.all([quote, chart]); await rejected;
    assert.equal(count, 1); assert.equal(a.status.state, "ready"); assert.deepEqual(a, b); assert.equal(a.entries?.[0].name, "애플");
    assert.equal((await loadUsWatchlist()).status.state, "ready"); assert.equal(count, 1);
  } finally { globalThis.fetch = saved; }
});


test("F5 N1: unsupported history survives the real US adapter", async () => {
  await fixture(url => url.includes("symbols/overseas") ? { items: [{ symbol: "AAPL", exchange: "NAS" }] } : url.includes("inquire-ccnl") ? { rt_cd: "1", msg1: "모의투자 TR 이 아닙니다" } : { rt_cd: "0", output: [] }, 200, async () => {
    const patch = await usDeskLiveAdapter.fetchOrders!({ code: "AAPL", session: "regular", timeframe: "D" });
    assert.equal(patch.overlay.orderHistory?.phase, "unsupported");
    assert.notEqual(patch.overlay.orderMeta?.pendingStatus?.phase, "failed");
    assert.equal(patch.retainOrders, true);
  });
});
