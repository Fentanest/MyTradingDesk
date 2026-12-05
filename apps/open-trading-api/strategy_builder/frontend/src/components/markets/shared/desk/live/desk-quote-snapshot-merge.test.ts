import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import {
  decodeLastKnownPrices,
  type LastKnownPriceQuote,
} from "@/lib/api/market";
import { toKrQuoteFrame } from "./kr";
import { toLastKnownQuoteSnapshot, type LsTickFrame } from "./stream";
import type { DeskLiveQuoteFrame, DeskLiveQuoteSnapshot } from "./types";
import { toUsQuoteFrame } from "./us";
import {
  createQuoteOnlyStore,
  applyDisplayQuoteBootstrap,
  quoteSnapshotAfter,
  quoteSourceLabel,
} from "./useQuoteOnlyStream";

const fridayQuoted = Date.parse("2026-09-18T06:29:59Z");

function raw(overrides: Partial<LastKnownPriceQuote> = {}): LastKnownPriceQuote {
  return {
    kind: "snapshot",
    market: "kr",
    symbol: "005930",
    quote_axis: "krx",
    price: 71_000,
    source: "feed_snapshot",
    price_date: "2026-09-18",
    quoted_at: "2026-09-18T06:29:59Z",
    observed_at: "2026-09-20T01:00:00Z",
    stale_reason: "trading_day_elapsed",
    durable_at: "2026-09-18T06:30:00Z",
    ...overrides,
  };
}

function snapshot(overrides: Partial<DeskLiveQuoteSnapshot> = {}): DeskLiveQuoteSnapshot {
  return {
    kind: "snapshot",
    code: "005930",
    price: 71_000,
    change: null,
    changeRate: null,
    strength: null,
    tradeTime: "",
    ts: 0,
    axis: "J",
    tradingDate: "2026-09-18",
    source: "feed_snapshot",
    priceDate: "2026-09-18",
    quotedAt: fridayQuoted,
    observedAt: Date.parse("2026-09-20T01:00:00Z"),
    staleReason: "trading_day_elapsed",
    durableAt: Date.parse("2026-09-18T06:30:00Z"),
    ...overrides,
  };
}

function krFrameRaw(): LsTickFrame {
  return {
    code: "005930",
    feed_mode: "krx",
    market_cls_code: "2",
    krx_regular_window: true,
    price: 72_000,
    change: 900,
    change_pct: 1.27,
    trade_volume: 2,
    acc_volume: 10,
    open: 71_500,
    high: 72_100,
    low: 71_400,
    strength: 101,
    date: "20260921",
    trade_time: "100000",
    tz: "Asia/Seoul",
    // 수신 시각을 의도적으로 훨씬 뒤로 둬도 quotedAt에는 들어가지 않아야 한다.
    recv_ts: Date.parse("2026-09-21T12:00:00Z"),
    present: true,
  };
}

function krFrame(overrides: Partial<LsTickFrame> = {}): DeskLiveQuoteFrame {
  const normalized = toKrQuoteFrame({ ...krFrameRaw(), ...overrides });
  assert.ok(normalized, "국내 주식 실제 normalizer가 프레임을 만들어야 한다");
  return normalized;
}

function usFrameRaw(): LsTickFrame {
  return {
    code: "AAPL",
    feed_mode: "unified",
    price: 250,
    change: 1,
    change_pct: 0.4,
    trade_volume: 1,
    acc_volume: 10,
    open: 249,
    high: 251,
    low: 248,
    date: "20260921",
    trade_time: "100000",
    kor_date: "20260921",
    kor_time: "230000",
    tz: "America/New_York",
    session_code: "regular",
    recv_ts: Date.parse("2026-09-21T15:00:00Z"),
    present: true,
  };
}

function usFrame(overrides: Partial<LsTickFrame> = {}): DeskLiveQuoteFrame {
  const normalized = toUsQuoteFrame({ ...usFrameRaw(), ...overrides });
  assert.ok(normalized, "미국 주식 실제 normalizer가 프레임을 만들어야 한다");
  return normalized;
}

test("11필드 응답을 보존하고 unavailable과 손상 응답을 구분한다", () => {
  const decoded = decodeLastKnownPrices({
    source: "ls-last-known",
    market: "kr",
    quote_axis: "krx",
    quotes: [raw(), raw({ symbol: "000660", price: null, source: "unavailable", price_date: "", quoted_at: null, observed_at: null, stale_reason: "last_known_absent", durable_at: null })],
  });
  assert.deepEqual(decoded.quotes[0], raw());
  assert.equal(toLastKnownQuoteSnapshot(decoded.quotes[1], "kr"), null);
  assert.throws(
    () => decodeLastKnownPrices({ ...decoded, quotes: [{ ...raw(), durable_at: 17 }] }),
    /11필드 계약/,
  );
});

test("국장·미장 실제 normalizer가 시장 원문 체결 시각과 거래일을 보존한다", () => {
  const kr = krFrame();
  assert.equal(kr.tradeTs, Date.parse("2026-09-21T01:00:00Z") / 1_000);
  assert.equal(kr.tradingDate, "2026-09-21");
  assert.equal(kr.ts, Date.parse("2026-09-21T12:00:00Z"));

  const us = usFrame();
  assert.equal(us.tradeTs, Date.parse("2026-09-21T14:00:00Z") / 1_000);
  assert.equal(us.tradingDate, "2026-09-21");
  assert.equal(us.axis, "regular");

  const invalidKrClock = toKrQuoteFrame({ ...krFrameRaw(), date: "20260231" });
  assert.ok(invalidKrClock);
  assert.equal(invalidKrClock.tradeTs, null);
  assert.equal(invalidKrClock.tradingDate, null);
  assert.equal(usFrame({ kor_date: undefined }).tradeTs, null);
});

test("regular KR live tape follows dated windows and explicit off-hours codes", () => {
  assert.equal(krFrame({ session_code: "regular" }).axis, "J");
  assert.equal(krFrame({ trade_time: "154500", session_code: "regular", krx_regular_window: undefined }).axis, null);
  assert.equal(krFrame({ trade_time: "154500", session_code: "krx_post_offhours", krx_regular_window: true }).axis, "J");
  assert.equal(krFrame({ trade_time: "085959", krx_regular_window: false }).axis, null);
  assert.equal(krFrame({ trade_time: "083559", session_code: "krx_pre_offhours", krx_regular_window: false }).axis, null);
  assert.equal(krFrame({ trade_time: "153000", krx_regular_window: true }).axis, "J");
  assert.equal(krFrame({ session_code: "nxt_after", trade_time: "195959", krx_regular_window: false }).axis, null);
  assert.equal(krFrame({ feed_mode: "unified", session_code: "nxt_after", trade_time: "195959" }).axis, "UN");
});

test("금요일 공식 종가 뒤 월요일 SSE는 닫힘 상태에서도 더 늦은 거래일로 채택된다", () => {
  const store = createQuoteOnlyStore();
  store.reset("kr:J:005930");
  const close = snapshot({ source: "daily_close", quotedAt: null, price: 71_100 });
  assert.equal(store.applySnapshots([close], "J", "closed", "kr:J:005930"), 1);
  const accepted = store.apply([krFrame()], "J", "closed", Date.now());
  assert.equal(accepted.length, 1);
  assert.equal(store.getSnapshot().byCode["005930"].price, 72_000);
  assert.equal(store.getSnapshot().byCode["005930"].quotedAt, Date.parse("2026-09-21T01:00:00Z"));
});

test("월요일 SSE 뒤 늦게 도착한 금요일 종가는 가격을 역행시키지 않는다", () => {
  const store = createQuoteOnlyStore();
  store.reset("kr:J:005930");
  assert.equal(store.apply([krFrame()], "J", "open", 1).length, 1);
  const lateClose = snapshot({ source: "daily_close", quotedAt: null, price: 71_100 });
  assert.equal(store.applySnapshots([lateClose], "J", "closed", "kr:J:005930"), 0);
  assert.equal(store.getSnapshot().byCode["005930"].price, 72_000);
});

test("수신 시각이 늦어도 원문 체결 시각이 과거인 SSE는 무시한다", () => {
  const store = createQuoteOnlyStore();
  store.reset("kr:J:005930");
  store.apply([krFrame()], "J", "open", 1);
  const past = krFrame({
    price: 71_800,
    trade_time: "095959",
    recv_ts: Date.parse("2026-09-22T12:00:00Z"),
  });
  assert.equal(store.apply([past], "J", "open", 2).length, 0);
  assert.equal(store.getSnapshot().byCode["005930"].price, 72_000);
});

test("같은 거래일은 열린 축에서 timed SSE, 닫힌 축에서 daily_close가 우선한다", () => {
  const close = snapshot({
    source: "daily_close",
    priceDate: "2026-09-21",
    tradingDate: "2026-09-21",
    quotedAt: null,
    price: 72_100,
  });
  const live = krFrame();

  const open = createQuoteOnlyStore();
  open.reset("kr:J:005930");
  open.applySnapshots([close], "J", "open", "kr:J:005930");
  assert.equal(open.apply([live], "J", "open", 1).length, 1);
  assert.equal(open.getSnapshot().byCode["005930"].price, 72_000);

  const closed = createQuoteOnlyStore();
  closed.reset("kr:J:005930");
  closed.apply([live], "J", "closed", 1);
  assert.equal(closed.applySnapshots([close], "J", "closed", "kr:J:005930"), 1);
  assert.equal(closed.getSnapshot().byCode["005930"].price, 72_100);
});

test("표시 snapshot은 실제 축을 보존하고 live 프레임·요청 세대는 격리한다", () => {
  const store = createQuoteOnlyStore();
  store.reset("kr:J:005930");
  assert.equal(store.applySnapshots([snapshot({ axis: "NX" })], "J", "closed", "kr:J:005930"), 0);
  assert.equal(store.getSnapshot().byCode["005930"], undefined);
  assert.equal(store.apply([krFrame({ feed_mode: "nxt" })], "J", "open", 1).length, 0);
  assert.equal(store.applySnapshots([snapshot({ price: 99_999 })], "J", "closed", "kr:J:000660"), 0);
  const close = snapshot({ source: "daily_close", quotedAt: null });
  assert.equal(close.ts, 0);
  assert.equal(store.applySnapshots([close], "J", "closed", "kr:J:005930"), 1);
  assert.equal(store.getSnapshot().byCode["005930"].axis, "J");
  assert.equal(store.getSnapshot().byCode["005930"].ts, 0);
});

test("observed_at과 durable_at은 가격 선후를 바꾸지 않고 출처 라벨은 날짜·시각을 밝힌다", () => {
  const older = snapshot({ quotedAt: fridayQuoted - 1_000, observedAt: fridayQuoted + 999_000, durableAt: fridayQuoted + 999_000 });
  const newer = snapshot({ quotedAt: fridayQuoted, observedAt: fridayQuoted - 999_000, durableAt: fridayQuoted - 999_000 });
  assert.equal(quoteSnapshotAfter(older, newer, "open"), false);
  assert.equal(quoteSourceLabel(snapshot({ source: "daily_close", quotedAt: null }), "kr"), "정규장 종가 · 2026-09-18");
  assert.match(quoteSourceLabel(newer, "kr") ?? "", /^마지막 체결 · 2026.*09.*18.* KST$/);
});

test("국장·미장 지난 세션 마지막 값은 같은 구성 요소에서 시장 형식 날짜·시각을 표기한다", () => {
  const timed = Date.parse("2026-12-04T10:59:59Z");
  const trade = snapshot({ source: "feed_snapshot", priceDate: "2026-12-04", quotedAt: timed });
  assert.equal(quoteSourceLabel(trade, "kr"), "마지막 체결 · 2026. 12. 04. 19:59:59 KST");
  assert.equal(quoteSourceLabel(trade, "us"), "마지막 체결 · 2026. 12. 04. 05:59:59 ET");
  // 일봉 종가는 실제 체결 시각 증거가 없다 — 날짜만 말하고 시각을 지어내지 않는다.
  const close = snapshot({ source: "daily_close", priceDate: "2026-12-04", quotedAt: null });
  assert.equal(quoteSourceLabel(close, "kr"), "정규장 종가 · 2026-12-04");
  assert.equal(quoteSourceLabel(close, "us"), "정규장 종가 · 2026-12-04");
});

test("US display uses the latest recorded session, keeps it through empty polls, and never turns a snapshot into an event", () => {
 const store = createQuoteOnlyStore();
 let key = "us:regular:closed:2026-11-11:AAPL,NEW";
 store.reset(key);
 const prior = toLastKnownQuoteSnapshot(raw({market:"us", symbol:"AAPL", quote_axis:"after", price:350.84, price_date:"2026-11-09", change:3.84, change_pct:1.11}), "us")!;
 assert.equal(prior.changeRate,1.11);
 assert.equal(prior.ts,0);
 assert.equal(store.applySnapshots([prior],"regular","open",key),1);
 assert.equal(store.getSnapshot().byCode.AAPL.price,350.84);
 assert.equal(store.getSnapshot().byCode.NEW,undefined);
 key = "us:after:open:2026-11-12:AAPL,NEW";
 store.reset(key);
 assert.equal(store.applySnapshots([],"after","open",key),0);
 store.fail("offline");
 assert.equal(store.getSnapshot().byCode.AAPL.price,350.84);
 assert.equal(store.getSnapshot().byCode.AAPL.ts,0);
 const older = {...prior, quotedAt:prior.quotedAt!-1,price:1};
 assert.equal(store.applySnapshots([older],"after","open",key),0);
 const newer = {...prior, quotedAt:prior.quotedAt!+1,price:351};
 assert.equal(store.applySnapshots([newer],"after","open",key),1);
 assert.equal(store.getSnapshot().byCode.AAPL.price,351);
 const live = usFrame({date:"20261110",trade_time:"193000",kor_date:"20261111",kor_time:"093000",session_code:"after",price:352,change:5,change_pct:1.44,recv_ts:Date.parse("2026-11-11T00:30:00Z")});
 assert.equal(store.apply([live],"after","open",100).length,1);
 assert.equal(store.getSnapshot().byCode.AAPL.price,352);
 store.applySnapshots([],"after","open",key);
 assert.equal(store.getSnapshot().byCode.AAPL.price,352);
});

test("closed US bootstrap retains feed_snapshot through the hook's actual normalization path", () => {
  const store = createQuoteOnlyStore();
  const key = "us:regular:closed:2026-11-11:AAPL";
  store.reset(key);
  const quote = raw({ market: "us", symbol: "AAPL", quote_axis: "after", price: 350.84, change: 3.84, change_pct: 1.11 });
  applyDisplayQuoteBootstrap(store, { source: "ls-last-known", market: "us", quote_axis: "regular", quotes: [quote] },
    "us", { axis: "regular", state: "closed", tradingDate: "2026-11-11" }, key);
  assert.equal(store.getSnapshot().byCode.AAPL.price, 350.84);
  assert.equal(store.getSnapshot().byCode.AAPL.source, "feed_snapshot");
  assert.equal(store.getSnapshot().byCode.AAPL.changeRate, 1.11);
});

test("closed US bootstrap keeps daily_close when a later response carries a same-axis feed_snapshot", () => {
  const store = createQuoteOnlyStore();
  const key = "us:regular:closed:2026-12-04:AAPL";
  store.reset(key);
  const daily = raw({
    market: "us", symbol: "AAPL", quote_axis: "regular", price: 200,
    source: "daily_close", price_date: "2026-12-04", quoted_at: null, observed_at: null,
    stale_reason: "official_daily_close", requested_axis: "regular",
    requested_axis_open: false, requested_axis_date: "2026-12-04",
  });
  applyDisplayQuoteBootstrap(store, { source: "ls-last-known", market: "us", quote_axis: "regular", quotes: [daily] },
    "us", { axis: "regular", state: "closed", tradingDate: "2026-12-04" }, key);
  assert.equal(store.getSnapshot().byCode.AAPL.price, 200);

  const later = raw({
    market: "us", symbol: "AAPL", quote_axis: "regular", price: 205,
    source: "feed_snapshot", price_date: "2026-12-04", quoted_at: "2026-12-04T21:00:00Z", observed_at: null,
    stale_reason: "last_observation", requested_axis: "regular",
    requested_axis_open: true, requested_axis_date: "2026-12-04",
  });
  applyDisplayQuoteBootstrap(store, { source: "ls-last-known", market: "us", quote_axis: "regular", quotes: [later] },
    "us", { axis: "regular", state: "closed", tradingDate: "2026-12-04" }, key);
  assert.equal(store.getSnapshot().byCode.AAPL.price, 200);
  assert.equal(store.getSnapshot().byCode.AAPL.source, "daily_close");
});

test("KR last observation keeps its own change across midnight without becoming an order event", async () => {
  const { deskOrderEventPrice } = await import("./order-event-price");
  const prior = toLastKnownQuoteSnapshot(raw({ change: 4_300, change_pct: 6.44 }), "kr")!;
  assert.equal(prior.changeRate, 6.44);
  assert.equal(prior.change, 4_300);
  assert.equal(prior.priceDate, "2026-09-18");
  assert.equal(prior.ts, 0);
  assert.equal(deskOrderEventPrice({market:"kr",requiresSessionAuthority:false, orderAuthority:{state:"unavailable",reason:"fixture"},nowMono:0,session:"J",selectedQuote:prior,quoteStreamFresh:false}),null);
  const store=createQuoteOnlyStore();
  store.reset("kr:J:open::005930");
  store.applySnapshots([prior],"J","open","kr:J:open::005930");
  store.applySnapshots([],"J","open","kr:J:open::005930");
  assert.equal(store.getSnapshot().byCode["005930"].changeRate,6.44);
  store.apply([krFrame()],"J","open",1);
  assert.equal(store.getSnapshot().byCode["005930"].changeRate,1.27);
  assert.equal(toLastKnownQuoteSnapshot(raw(),"kr")!.changeRate,null);
  assert.equal(toLastKnownQuoteSnapshot(raw({change:0,change_pct:0}),"kr")!.changeRate,0);
});

test("selected axis replaces a newer fallback and fallback labels keep the actual source",()=>{
 for(const [market,code,axis,other,label] of [["kr","005930","J","UN","통합"],["us","AAPL","regular","after","애프터"]] as const){
  const store=createQuoteOnlyStore(),key=`${market}:${axis}:open::${code}`;store.reset(key);
  const fallback=snapshot({code,axis:other,price:129,priceDate:"2026-11-11",quotedAt:Date.parse("2026-11-11T10:59:59Z")});
  store.applySnapshots([fallback],axis,"open",key);
  assert.match(quoteSourceLabel(fallback,market,axis)!,new RegExp(label+" 체결"));
  const exact=snapshot({code,axis,price:131,priceDate:"2026-11-10",quotedAt:null,source:"daily_observation"});
  store.applySnapshots([exact],axis,"open",key);assert.equal(store.getSnapshot().byCode[code].price,131);
  store.applySnapshots([fallback],axis,"open",key);assert.equal(store.getSnapshot().byCode[code].price,131);
  assert.match(quoteSourceLabel(exact,market,axis)!,/일봉 시세/);
  assert.doesNotMatch(quoteSourceLabel(exact,market,axis)!,/종가|마지막 체결/);
 }
});

test("same-price observations do not borrow another axis's change",()=>{
 const store=createQuoteOnlyStore(),key='kr:J:open::005930';store.reset(key);
 store.applySnapshots([snapshot({axis:'UN',price:71000,change:1000,changeRate:1.43})],'J','open',key);
 store.applySnapshots([snapshot({axis:'J',price:71000,change:null,changeRate:null})],'J','open',key);
 assert.equal(store.getSnapshot().byCode['005930'].axis,'J');assert.equal(store.getSnapshot().byCode['005930'].change,null);assert.equal(store.getSnapshot().byCode['005930'].changeRate,null);
});

test("polls correct the prior close on the same displayed and latest observation", () => {
  const store = createQuoteOnlyStore();
  const key = "kr:UN:closed:2026-11-27:035420";
  store.reset(key);
  const old = snapshot({
    code: "035420", axis: "UN", price: 164000, priceDate: "2026-11-27",
    quotedAt: Date.parse("2026-11-27T10:59:59Z"), referenceTradingDate: "2026-11-27",
    previousClose: 172500, previousCloseDate: "2026-11-13", change: -8500, changeRate: -4.93,
  });
  const fresh = { ...old, previousClose: 160200, previousCloseDate: "2026-11-26", change: 3800, changeRate: 2.37 };
  const apply = (quote: DeskLiveQuoteSnapshot) => store.applySnapshots([quote], "UN", "closed", key);
  const check = (base: number, rate: number) => {
    for (const quotes of [store.getSnapshot().displayByCode, store.getSnapshot().byCode]) {
      const quote = quotes?.["035420"];
      assert.ok(quote);
      assert.equal(quote.axis, "UN");
      assert.equal(quote.quotedAt, old.quotedAt);
      assert.equal(quote.price, 164000);
      assert.equal(quote.previousClose, base);
      assert.equal(quote.previousCloseDate, "2026-11-26");
      assert.equal(quote.changeRate, rate);
    }
  };
  apply(old);
  apply(fresh);
  check(160200, 2.37);
  apply(old);
  apply({ ...fresh, axis: "J", previousClose: 161000, changeRate: 1.86 });
  check(160200, 2.37);
  apply({ ...fresh, previousClose: 160000, change: 4000, changeRate: 2.5 });
  check(160000, 2.5);

  store.reset(key);
  // Use an empty slot so the second snapshot supplies the missing basis.
  const sparse = { ...old, code: "035421", previousClose: null, previousCloseDate: undefined, change: null, changeRate: null };
  apply(sparse);
  apply({ ...sparse, previousClose: 160200, change: 3800, changeRate: 2.37 });
  assert.equal(store.getSnapshot().byCode["035421"].previousClose, 160200);
  assert.equal(store.getSnapshot().displayByCode?.["035421"]?.changeRate, 2.37);
});
