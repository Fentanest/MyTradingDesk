/** U7 actual adapter/HTTP and bounded list races. No broker or configured API. */
import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { createUsListLoader, usCurrentQuoteAxis, usQuoteSampleCurrent } from "./us-watchlist";
import { usDeskLiveAdapter } from "./us";
import { presentationForMarket } from "../presentation";
import type { SessionAuthority } from "@/lib/api/session-authority";
const at = Date.parse("2026-09-04T14:00:00Z");
const entries = [{ symbol: "AAPL", name: "Apple", exchange: "NAS" }, { symbol: "IBM", name: "IBM", exchange: "NYS" }];
const frame = { code: "AAPL", present: true, price: 123, change_pct: 2, tz: "America/New_York", date: "20260904", trade_time: "100000", session_code: "regular", recv_ts: at, open: 120, high: 124, low: 119, acc_volume: 10 };
function authority(instant: string | number, active: NonNullable<SessionAuthority["active_session"]>, tradingDate: string): SessionAuthority {
  const asOf = Math.floor((typeof instant === "number" ? instant : Date.parse(instant)) / 1000);
  return {
    schema_version: 1,
    market: "us",
    exchange: "NAS",
    state: "open",
    reason: "session_open",
    as_of: asOf,
    valid_until: asOf + 20,
    active_session: active,
    trading_date: tradingDate,
    session_start_ts: asOf - 60,
    calendar_state: "confirmed_open",
    basis: "confirmed",
    slot_generation: "a".repeat(64),
    calendar_generation: "b".repeat(64),
    authority_generation: "c".repeat(64),
    server_remaining_ms: 20_000,
  };
}
test("U7 actual list success with zero/partial quotes, stale/error/empty and selected metadata", async () => {
  const fetch0 = globalThis.fetch, now0 = Date.now;let now=at, listError=false, empty=false, quoteError=false;let quotes: unknown[]=[];const calls:string[]=[];
  Date.now=()=>now;
  globalThis.fetch=async(input)=>{const url=String(input);calls.push(url);
    if(url.includes("/api/symbols/overseas/search"))return Response.json({items:entries});
    if(url.includes("/api/markets/watchlists/overseas"))return new Response(JSON.stringify(listError ? {message:"list unauthorized"}:{status:"success",data:{entries:empty?[]:entries}}),{status:listError?401:200});
    if(url.includes("/api/markets/realtime/prices?"))return new Response(JSON.stringify(quoteError?{message:"quote unauthorized"}:{quotes}),{status:quoteError?401:200});
    throw new Error(`Unexpected request ${url}`);
  };
  const ctx={code:"IBM",session:"regular",timeframe:"D",usAuthority:authority(at,"regular","2026-09-04")};
  try {
    let p=await usDeskLiveAdapter.fetchQuote(ctx);
    assert.deepEqual(p.overlay.watchlist?.map(x=>[x.code,x.price,x.rate]),[["AAPL",null,null],["IBM",null,null]]);
    assert.equal(p.overlay.watchlistStatus?.state,"ready");assert.equal(p.quoteError,undefined);assert.deepEqual(p.overlay.tiles,[]);
    quotes=[frame];p=await usDeskLiveAdapter.fetchQuote(ctx);
    assert.equal(p.overlay.watchlist?.length,2);assert.equal(p.overlay.watchlist?.[0].price,123);assert.equal(p.overlay.watchlist?.[1].exchange,"NYS");assert.equal(p.overlay.watchlist?.[1].price,null);
    quoteError=true;p=await usDeskLiveAdapter.fetchQuote(ctx);assert.ok(p.quoteError);assert.equal(p.overlay.watchlistStatus?.state,"ready");assert.ok(p.overlay.watchlist?.every(x=>x.price===null));
    quoteError=false;listError=true;now+=300_001;p=await usDeskLiveAdapter.fetchQuote(ctx);assert.equal(p.overlay.watchlistStatus?.state,"stale");assert.equal(p.overlay.watchlist?.length,2);
    listError=false;empty=true;p=await usDeskLiveAdapter.fetchQuote({...ctx,code:""});assert.equal(p.overlay.watchlistStatus?.state,"empty");assert.deepEqual(p.overlay.watchlist,[]);
    assert.ok(calls.every(x=>x.includes("watchlists/overseas")||x.includes("realtime/prices")||x.includes("symbols/overseas/search")));
  } finally {globalThis.fetch=fetch0;Date.now=now0;}
});
test("U7 loader initial error, true empty and stale empty are distinct",async()=>{
  let fail=true;const now0=Date.now;let now=at;Date.now=()=>now;
  const loader=createUsListLoader(async()=>{if(fail)throw Error("401 unauthorized");return [];});
  try {let r=await loader.load();assert.equal(r.entries,undefined);assert.equal(r.status.state,"error");fail=false;r=await loader.load();assert.equal(r.status.state,"empty");now+=300_001;fail=true;r=await loader.load();assert.deepEqual(r.entries,[]);assert.equal(r.status.state,"stale");}finally{Date.now=now0;}
});
test("U7 late success and late error cannot replace newer list; abort cannot commit",async()=>{
  for(const error of [false,true]){
    let resolve!:(x:typeof entries)=>void,reject!:(e:Error)=>void;let n=0;
    const loader=createUsListLoader(()=>++n===1?new Promise((a,b)=>{resolve=a;reject=b;}):Promise.resolve(entries));
    const old=loader.load();const rejected=assert.rejects(old);await loader.load();if(error)reject(Error("late"));else resolve([]);await rejected;assert.deepEqual(loader.peek()?.entries,entries);
  }
  let resolve!:(x:typeof entries)=>void;const loader=createUsListLoader(()=>new Promise(a=>{resolve=a;}));const c=new AbortController();const old=loader.load(c.signal);const rejected=assert.rejects(old);c.abort();resolve(entries);await rejected;assert.equal(loader.peek(),null);
});
test("U7 ET source date/time/axis must agree; receive time alone proves nothing",()=>{
  const regular = authority(at, "regular", "2026-09-04");
  assert.equal(usCurrentQuoteAxis(frame,"regular",regular),"regular");
  for(const bad of [{...frame,session_code:"after"},{...frame,date:"20260903"},{...frame,tz:undefined},{...frame,trade_time:"100001"},{...frame,date:"20260231"},{recv_ts:at,session_code:"regular"}])assert.equal(usCurrentQuoteAxis(bad,"regular",regular),null);
  assert.equal(usCurrentQuoteAxis(frame,"pre",regular),null);
  for(const [instant,date,time,code] of [["2026-09-06T21:00:00-04:00","20260906","210000","daytime"],["2026-09-07T04:30:00-04:00","20260907","043000","premarket"],["2026-09-07T10:00:00-04:00","20260907","100000","regular"],["2026-09-07T17:00:00-04:00","20260907","170000","after"]]){
    const t=Date.parse(instant);assert.equal(usCurrentQuoteAxis({...frame,date,trade_time:time,session_code:code},code,authority(t,code as NonNullable<SessionAuthority["active_session"]>,"2026-09-07")),code);
  }
  assert.equal(usQuoteSampleCurrent({axis:"regular",tradingDate:"2026-09-04"},"regular",regular),true);
  assert.equal(usQuoteSampleCurrent({axis:"regular",tradingDate:"2026-09-03"},"regular",regular),false);
});
test("U7 both currency formatters preserve missing vs true zero",()=>{
  for(const market of ["kr","us"] as const){const p=presentationForMarket(market);assert.equal(p.price(null),"―");assert.notEqual(p.price(0),"―");}
});

test("TestAstraF1USFeedParity: special-day quote and stream consumers use calendar authority", async () => {
  const { usFrameAxis, usFrameTradingDate, usFrameTradeTs } = await import("./us");
  const specialFrame = { ...frame, date: "20261127", trade_time: "140000", session_code: "after", kor_date: "20261128", kor_time: "040000" };
  const specialAuthority = { ...authority("2026-11-27T14:00:00-05:00", "after", "2026-11-27"), session_start_ts: Date.parse("2026-11-27T13:00:00-05:00") / 1000 };
  assert.equal(usCurrentQuoteAxis(specialFrame, undefined, specialAuthority), "after");
  assert.equal(usFrameAxis(specialFrame), "after");
  assert.equal(usFrameTradingDate(specialFrame), "2026-11-27");
  assert.equal(usFrameTradeTs(specialFrame), Date.parse("2026-11-27T14:00:00-05:00") / 1000);
  assert.equal(usCurrentQuoteAxis({ ...specialFrame, trade_time: "125959" }, undefined, specialAuthority), null);
  const unknownFrame = { ...specialFrame, trade_time: "020000", session_code: "unknown", kor_date: "20261127", kor_time: "160000" };
  assert.equal(usCurrentQuoteAxis(unknownFrame, undefined, { ...specialAuthority, state: "unknown", active_session: null, trading_date: null, session_start_ts: null }), null);
  assert.equal(usFrameAxis(unknownFrame), null);
  assert.equal(usFrameTradingDate(unknownFrame), null);
  assert.equal(usFrameTradeTs(unknownFrame), null);
});


test("R3-B: newer REST quotes require a fresh server authority; changed identity and future clocks stay rejected", async () => {
  const fetch0 = globalThis.fetch, now0 = Date.now;
  Date.now = () => at + 10_000;
  let refreshed = authority(at + 10_000, "regular", "2026-09-04");
  const newer = { ...frame, trade_time: "100005" };
  let quote = newer;
  const calls: string[] = [];
  globalThis.fetch = async input => {
    const url = String(input); calls.push(url);
    if (url.includes("symbols/overseas/search")) return Response.json({ items: [{ symbol: "AAPL", exchange: "NAS" }, { symbol: "IBM", exchange: "NYS" }] });
    if (url.includes("watchlists/overseas")) return Response.json({ status: "success", data: { entries } });
    if (url.includes("realtime/prices")) return Response.json({ quotes: [quote] });
    if (url.includes("session-authority")) return Response.json(refreshed);
    throw new Error(`Unexpected request ${url}`);
  };
  const ctx = { code: "AAPL", session: "regular", timeframe: "D", usAuthority: authority(at, "regular", "2026-09-04") };
  try {
    assert.equal(usCurrentQuoteAxis(newer, ctx.session, ctx.usAuthority), null);
    const accepted = await usDeskLiveAdapter.fetchQuote(ctx);
    assert.equal(accepted.overlay.tiles?.length, 4);
    assert.equal(accepted.overlay.tiles?.[0].value, "120.00");
    assert.ok(calls.findIndex(x => x.includes("session-authority")) > calls.findIndex(x => x.includes("realtime/prices")));
    refreshed = { ...refreshed, authority_generation: "d".repeat(64) };
    assert.deepEqual((await usDeskLiveAdapter.fetchQuote(ctx)).overlay.tiles, []);
    refreshed = authority(at + 10_000, "regular", "2026-09-04");
    quote = { ...newer, trade_time: "100011" };
    assert.deepEqual((await usDeskLiveAdapter.fetchQuote(ctx)).overlay.tiles, []);
  } finally { globalThis.fetch = fetch0; Date.now = now0; }
});
