import "@/test-support/network-isolation";
import test from "node:test";
import assert from "node:assert/strict";
import { krDeskLiveAdapter } from "./kr";
import { fetchLastDeskOrderbook } from "./orderbook";
import { fetchContextFinancials } from "./financials";
import { fetchContextStockInfo } from "./stock-info";
import { mergeOrderRows } from "./domain-factories";
import { getDeskHistory, deskHistoryRange } from "@/lib/api/desk-history";
import { createQuoteOnlyStore, quoteSourceLabel } from "./useQuoteOnlyStream";
import { toLastKnownQuoteSnapshot } from "./stream";
import type { DeskOrder } from "../types";

async function fixture(body: (url: string) => unknown, run: () => Promise<void>) {
  const prior = globalThis.fetch;
  globalThis.fetch = async input => Response.json(body(String(input)));
  try { await run(); } finally { globalThis.fetch = prior; }
}
const ctx = { code: "009150", session: "J", timeframe: "D" };

test("D24/D54 cold closed-market membership survives zero prices; normal quote preserves identity", async () => {
  let present = false;
  await fixture(url => url.includes("watchlists") ? { status: "success", data: { entries: [
    { code: "A000660", name: "SK하이닉스", symbol_verified: true }, { code: "A009150", name: "삼성전기", symbol_verified: true },
  ] } } : { quotes: [{ code: "009150", present, price: 1155000, change: -1000, change_pct: -1, feed_mode: "krx" }] }, async () => {
    const empty = await krDeskLiveAdapter.fetchQuote(ctx);
    assert.deepEqual(empty.overlay.watchlist?.map(x => [x.code, x.price]), [["000660", null], ["009150", null]]);
    assert.equal(empty.quoteError, "시세 조회 실패");
    present = true;
    const good = await krDeskLiveAdapter.fetchQuote(ctx);
    assert.equal(good.overlay.watchlist?.find(x => x.code === "009150")?.price, 1155000);
    assert.equal(good.overlay.watchlist?.find(x => x.code === "000660")?.price, null);
  });
});

test("D25 original book date and axis survive; another symbol or axis is rejected", async () => {
  const book = { stock_code: "009150", quote_axis: "krx", present: true, price_date: "2026-10-20", quoted_at: "2026-10-20T06:30:00Z",
    source: "feed_snapshot", ask_prices: [1156000], ask_volumes: [2], bid_prices: [1155000], bid_volumes: [3], total_bid_volume: 3, total_ask_volume: 2 };
  await fixture(() => ({ market: "kr", quote_axis: "krx", orderbooks: [book] }), async () => {
    const patch = await fetchLastDeskOrderbook(ctx, "kr");
    assert.equal(patch.overlay.orderbookMeta?.displayOnly, true);
    assert.match(patch.overlay.orderbookMeta!.syncedAt, /2026.*10.*20.*15:30:00 KST/);
    assert.equal(patch.overlay.bids?.[0].px, 1155000);
    book.stock_code = "000660";
    await assert.rejects(fetchLastDeskOrderbook(ctx, "kr"), /자료 없음/);
    book.stock_code = "009150";book.quote_axis = "nxt";
    await assert.rejects(fetchLastDeskOrderbook(ctx, "kr"), /자료 없음/);
  });
});

test("D25 quote failure does not discard a valid independently fetched book", async () => {
  const prior = globalThis.fetch;
  globalThis.fetch = async input => {
    if(String(input).includes("prices?")) throw new Error("offline");
    return Response.json({market:"kr",quote_axis:"krx",orderbooks:[{stock_code:"009150",quote_axis:"krx",price_date:"2026-10-20",quoted_at:"2026-10-20T06:30:00Z",source:"feed_snapshot",present:true,ask_prices:[10],ask_volumes:[2],bid_prices:[9],bid_volumes:[3],recv_ts:1}]});
  };
  try {
    const patch=(await krDeskLiveAdapter.fetchOrderbook(ctx)).overlay;
    assert.equal(patch.bids?.[0].px,9);
    assert.deepEqual(patch.asks?.map(x=>[x.px,x.qty]),[[10,2]]);
    assert.deepEqual(patch.bids?.map(x=>[x.px,x.qty]),[[9,3]]);
    assert.equal(patch.orderbookMeta?.axis,"J");
    assert.equal(patch.orderbookMeta?.priceDate,"2026-10-20");
    assert.equal(patch.orderbookMeta?.displayOnly,true);
  }
  finally { globalThis.fetch = prior; }
});

test("D29 older request has a bounded range and never imports newer rows", async () => {
  const before = Date.parse("2026-10-01T00:00:00Z") / 1000;
  assert.equal(deskHistoryRange(before, "D", "kr").to, "2026-09-30");
  let url = "";
  await fixture(path => { url = path;return { venue: "krx", period: "D", candles: [
    {ts:before-86400,o:10,h:12,l:9,c:11,v:2}, {ts:before,o:10,h:12,l:9,c:11,v:2},
  ] }; }, async () => {
    const rows = await getDeskHistory({ ...ctx, market:"kr", before });
    assert.match(url, /from=2026-04-03&to=2026-09-30/);
    assert.deepEqual(rows.map(x=>x.time), [before-86400]);
  });
  await fixture(()=>({venue:"krx",candles:[],error:"failed"}), async()=>{
    await assert.rejects(getDeskHistory({...ctx,market:"kr",before}),/조회 실패/);
  });
});

test("P3 reused order number on another date stays distinct; same-date pending replaces history", () => {
  const row = { orderNo:"7",orderDate:"20261020",code:"AAPL",time:"10:00:00",side:"매수",priceType:"지정가",price:10,qty:2,openQty:1,status:"부분체결" } as DeskOrder;
  const rows = mergeOrderRows([row, {...row,orderDate:"20261019"}], [{...row,openQty:0}], x=>x,x=>x);
  assert.equal(rows.length,2);assert.equal(rows[0].openQty,0);
  assert.equal(mergeOrderRows([{...row,orderDate:undefined}], [{...row,orderDate:undefined}],x=>x,x=>x).length,2);
});

test("P18 failed financial periods remain null, normal zero remains zero, empty differs from failed", async () => {
  const history = [{id:"income_annual",title:"손익",granularity:"annual",periods:["2024","2025","2026"],failed_periods:["2025"],series:[{label:"매출",values:[1000000,null,0]}]}];
  await fixture(()=>({status:"ok",meta:{statement_history_groups:history}}),async()=>{
    const p = await fetchContextFinancials("kr","P11-FIN");
    assert.deepEqual(p.overlay.financials5y?.series[0].values,[1,null,0]);
    assert.deepEqual(p.overlay.financials5y?.series[0].failedPeriods,["2025"]);
  });
  await fixture(()=>({status:"empty",meta:{statement_history_groups:[]}}),async()=>{
    assert.deepEqual((await fetchContextFinancials("kr","P11-EMPTY")).overlay.financials5y?.years,[]);
  });
  await fixture(()=>({status:"ok",meta:{statement_history_groups:[{id:"fetch_failed",status:"failed",granularity:null}]}}),async()=>{
    await assert.rejects(fetchContextFinancials("kr","P11-FAILED"),/조회 실패/);
  });
});

test("DESK21 Finnhub million USD and Yahoo USD produce the same capitalization", async () => {
  for(const [ticker,source,cap] of [["P11-FH","Finnhub profile2 + metric","5004927.857"],["P11-YF","Yahoo Finance","5004927857000"]]) {
    await fixture(()=>({status:"ok",markdown:`- Source: ${source}\n- Market Cap: ${cap}`,meta:{},sources:[]}),async()=>{
      const p=await fetchContextStockInfo("us",ticker);
      assert.equal(p.overlay.stockInfo?.facts.find(x=>x.label==="시가총액")?.value,"$5.00T");
    });
  }
});

test("last full-day close is labelled with its date, failed refresh and older response retain it", () => {
  const s=toLastKnownQuoteSnapshot({kind:"snapshot",market:"kr",symbol:"009150",quote_axis:"krx",price:1125000,source:"daily_close_full",price_date:"2026-10-20",quoted_at:null,observed_at:null,durable_at:null,stale_reason:"regular_close_unavailable"},"kr")!;
  assert.equal(quoteSourceLabel(s,"kr"),"일봉 종가 · 2026-10-20");
  const store=createQuoteOnlyStore();store.reset("kr:J");store.applySnapshots([s],"J","closed","kr:J");store.fail("조회 실패");
  store.applySnapshots([{...s,priceDate:"2026-10-19",price:1190000}],"J","closed","kr:J");
  assert.equal(store.getSnapshot().byCode["009150"].price,1125000);
  assert.equal(store.applySnapshots([{...s,code:"000660"}],"J","closed","obsolete"),0);
});

test("Q6 explicit last-known absence is distinct from a failed lookup", async () => {
  const absent = { market: "kr", quote_axis: "krx", query_failed: false, orderbooks: [
    { stock_code: ctx.code, quote_axis: "krx", present: false, stale_reason: "last_known_absent" },
  ] };
  await fixture(() => absent, async () => {
    const result = await fetchLastDeskOrderbook(ctx, "kr");
    assert.equal(result.overlay.orderbookMeta, undefined);
    assert.match(result.partialNote!, /아직 관측된 호가/);
    absent.query_failed = true;
    await assert.rejects(fetchLastDeskOrderbook(ctx, "kr"));
  });
});

test("Q11 no US depth suppresses strength even if aggregate totals are present", async () => {
  await fixture(() => ({ market: "us", quote_axis: "regular", orderbooks: [{
    stock_code: "AAPL", quote_axis: "regular", present: true, price_date: "2026-11-03", source: "feed_snapshot",
    ask_prices: [101], bid_prices: [100], ask_volumes: [0], bid_volumes: [0], total_bid_volume: 200, total_ask_volume: 100,
  }] }), async () => {
    const result = await fetchLastDeskOrderbook({ ...ctx, code: "AAPL", session: "regular" }, "us");
    assert.equal(result.overlay.orderbookMeta?.orderbookStrength, null);
  });
});

/* ── UNCOVER: 호가 조회·등록 실패를 지우지 않는다 ─────────────────────── */
const uncoverBook = { stock_code: "009150", quote_axis: "krx", present: true, price_date: "2026-10-20", quoted_at: "2026-10-20T06:30:00Z",
  source: "feed_snapshot", ask_prices: [1156000], ask_volumes: [2], bid_prices: [1155000], bid_volumes: [3], total_bid_volume: 3, total_ask_volume: 2 };

test("close book shows the verified session and preserves both lookup failures and the stored time", async () => {
  let book = { ...uncoverBook, stale_reason: "closed_book_verified", price_date: "2026-11-27",
    quoted_at: "2026-11-27T10:59:59Z", source: "kis-close-orderbook", closing_session: "after" as string | undefined };
  let redisFailed = false;
  await fixture(() => ({ market: "kr", quote_axis: "krx", orderbooks: [book],
    redis_failed: redisFailed, query_failed: redisFailed }), async () => {
    const verified = await fetchLastDeskOrderbook(ctx, "kr");
    assert.equal(verified.overlay.orderbookMeta?.closingBook, true);
    assert.equal(verified.overlay.orderbookMeta?.closingSession, "after");
    assert.match(verified.overlay.orderbookMeta?.syncedAt ?? "", /2026.*11.*27.*19:59:59 KST/);
    book = { ...uncoverBook, closing_session: undefined, stale_reason: "closed_book_failed" };
    redisFailed = true;
    const failed = await fetchLastDeskOrderbook(ctx, "kr");
    assert.equal(failed.overlay.bids?.[0].px, 1155000);
    assert.match(failed.partialNote ?? "", /마감 호가 조회 실패.*실시간 호가 조회 실패.*2026.*10.*20.*15:30:00 KST/);
    assert.match(failed.overlay.orderbookMeta?.error ?? "", /마감 호가 조회 실패.*실시간 호가 조회 실패/);
  });
});

test("UNCOVER 조회 오류 응답 + 저장 호가 → 호가는 표시하고 실패 사유를 함께 싣는다", async () => {
  await fixture(() => ({ market: "kr", quote_axis: "krx", query_failed: true, orderbooks: [uncoverBook] }), async () => {
    const patch = await fetchLastDeskOrderbook(ctx, "kr");
    assert.equal(patch.overlay.bids?.[0].px, 1155000);
    assert.equal(patch.overlay.orderbookMeta?.displayOnly, true);
    assert.match(patch.overlay.orderbookMeta!.error!, /호가 조회 실패/);
  });
});

test("UNCOVER 실시간 등록 실패 → 다음 표시에 사유가 실리고 성공하면 사라진다", async () => {
  await fixture(() => ({ market: "kr", quote_axis: "krx", orderbooks: [uncoverBook] }), async () => {
    const reg = { fail: true };
    const call = () => fetchLastDeskOrderbook({ ...ctx, code: "009150" }, "kr", () => reg.fail ? Promise.reject(new Error("등록 거절 403")) : Promise.resolve());
    await call(); // 등록 결과는 비동기로 기록된다
    await new Promise(resolve => setTimeout(resolve, 0));
    assert.match((await call()).overlay.orderbookMeta!.error!, /등록 실패\(.+\)/);
    reg.fail = false;
    await call(); await new Promise(resolve => setTimeout(resolve, 0));
    assert.equal((await call()).overlay.orderbookMeta!.error, null);
  });
});

test("UNCOVER 축 불일치와 빈 호가는 서로 다른 사유로 거절한다", async () => {
  await fixture(() => ({ market: "kr", quote_axis: "nxt", orderbooks: [uncoverBook] }), async () => {
    await assert.rejects(fetchLastDeskOrderbook(ctx, "kr"), /축 불일치/);
  });
  await fixture(() => ({ market: "kr", quote_axis: "krx", orderbooks: [{ ...uncoverBook, ask_prices: [], bid_prices: [], ask_volumes: [], bid_volumes: [] }] }), async () => {
    await assert.rejects(fetchLastDeskOrderbook(ctx, "kr"), /빈 호가/);
  });
});

test("UNCOVER 등록 실패 사유에 영문이 섞여도 화면 문구(deskUserReason 통과 뒤)에 「호가 조회 실패」와 등록 실패가 함께 남는다", async () => {
  const { deskUserReason } = await import("../DeskEmptyState");
  await fixture(() => ({ market: "kr", quote_axis: "krx", query_failed: true, orderbooks: [uncoverBook] }), async () => {
    const call = () => fetchLastDeskOrderbook({ ...ctx, code: "009150" }, "kr", () => Promise.reject(new Error("fixture delayed registration")));
    await call(); await new Promise(resolve => setTimeout(resolve, 0));
    const shown = deskUserReason((await call()).overlay.orderbookMeta!.error!)!;
    assert.match(shown, /호가 조회 실패/);
    assert.match(shown, /호가 등록 실패/);
  });
});
