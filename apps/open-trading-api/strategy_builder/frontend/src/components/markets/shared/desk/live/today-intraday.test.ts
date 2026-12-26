import "@/test-support/network-isolation";
import { domainScopeSession, KR_RULES, US_RULES } from "./market-rules";
/** U11 actual Go wire, producer-required fields and independent epoch geometry.
 * No broker or browser-clock authority. Retained history and US remain separate. */
import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import ts from "typescript";
import { decodeTodayMinute } from "../../../../../lib/api/today-minute";
import { todayIntradayPatch, todayPlot, TodayResponseFence, resetTodayIntraday, lastRecordedIntradayPatch, retainLastIntraday } from "./today-intraday";
import { responseStillCurrent } from "./chart-check";
import { withDeskRequestTimeout, deskDomainTimeoutMs, DESK_HTTP_TIMEOUT_MS } from "./request-timeout";
import { createMinuteAcquisition } from "@/lib/api/minute-control";
import { HistoryBackfillPending } from "./history-backfill";
import { krDeskLiveAdapter } from "./kr";
import { DeskIntradayPanel, intradayVolumeBarWidth } from "../DeskFeaturePanels";
import type { MarketPresentation } from "../types";
import type { TodayMinuteResponse } from "../../../../../lib/api/today-minute";

const fixture=()=>JSON.parse(readFileSync(new URL("../../../../../lib/api/fixtures/n13-u11-today.json",import.meta.url),"utf8"));
test("N15 page-cap retry and missing range survive today decoding then expire",()=>{
 const wire=fixture();
 wire.provider_failure_reason="page_cap";
 wire.provider_retry_after=null;
 wire.provider_prefix_retry_after="2026-09-04T05:05:00+00:00";
 wire.provider_missing_range={start_ts:1788470000,end_ts_exclusive:1788473600};
 const held=decodeTodayMinute(wire,"005930","J");
 assert.equal(held.provider_prefix_retry_after,wire.provider_prefix_retry_after);
 assert.deepEqual(held.provider_missing_range,wire.provider_missing_range);
 wire.provider_prefix_retry_after=null;wire.provider_missing_range=null;wire.provider_failure_reason=null;
 const expired=decodeTodayMinute(wire,"005930","J");
 assert.equal(expired.provider_prefix_retry_after,null);
 assert.equal(expired.provider_missing_range,null);
});
test("N15 retained prefix stays stale beside a fresh tail",()=>{
 const raw=fixture();
 raw.candles[0].stale=true;raw.candles[0].source_acquired_at="2026-09-04T05:00:00+00:00";
 raw.candles[1].stale=false;raw.candles[1].source_acquired_at="2026-09-04T05:00:40Z";
 const patch=todayIntradayPatch(decodeTodayMinute(raw,"005930","J"));
 const points=patch.overlay.intraday!.points!;
 assert.equal(points[0].stale,true);assert.equal(points[0].sourceAcquiredAt,raw.candles[0].source_acquired_at);
 assert.equal(points[1].stale,false);assert.equal(points[1].sourceAcquiredAt,raw.candles[1].source_acquired_at);
 assert.match(patch.partialNote??"",/오래된 분봉 1개/);
 const presentation={price:(n:number)=>String(n),qty:(n:number)=>String(n)} as MarketPresentation;
 const html=renderToStaticMarkup(createElement(DeskIntradayPanel,{presentation,data:patch.overlay.intraday!}));
 assert.doesNotMatch(html, /<circle/); // Stale remains visible through the actual volume bars below.
 const bars=html.match(/<div[^>]*data-testid="today-volume"[^>]*>/g)??[];
 assert.match(bars[0]!,/class="ds-today-volume--stale"[^>]*data-today-bar-stale="true"/);
 assert.match(bars[1]!,/class="ds-today-volume--fresh"[^>]*data-today-bar-stale="false"/);
 assert.match(bars[0]!,/background:var\(--ds-ink-faint\);opacity:0\.6/);
 assert.match(bars[1]!,/background:var\(--ds-primary\);opacity:0\.75/);
 assert.match(html,/data-testid="today-volume-legend"[^>]*>.*오래된 분봉.*새 분봉/);
 assert.match(html,/오래된 분봉/);assert.match(html,/취득 2026-09-04T05:00:00\+00:00/);
});
test("N15 single-print volume is visible without changing normal slot width",()=>{
 const intraday=todayIntradayPatch(decodeTodayMinute(fixture(),"005930","J")).overlay.intraday!;
 const points=intraday.points!;const window=intraday.today!;
 const normal=points[0];const single=points[points.length-1];
 assert.ok((normal.tsEnd??0)>(normal.plotTs??0));
 assert.equal(single.tsEnd,single.plotTs);
 const normalWidth=((normal.tsEnd!-normal.plotTs!)/(window.endTs!-window.startTs!)*100);
 assert.deepEqual(intradayVolumeBarWidth(normal,window.startTs!,window.endTs!),{width:`${normalWidth}%`});
 assert.deepEqual(intradayVolumeBarWidth(single,window.startTs!,window.endTs!),{width:"2px",transform:"translateX(-50%)"});
 const presentation={price:(n:number)=>String(n),qty:(n:number)=>String(n)} as MarketPresentation;
 const html=renderToStaticMarkup(createElement(DeskIntradayPanel,{presentation,data:intraday}));
 const bars=html.match(/<div[^>]*data-testid="today-volume"[^>]*>/g)??[];
 assert.equal(bars.length,points.length);
 assert.match(bars[0]!,/width:[^;]+%/);
 assert.match(bars[bars.length-1]!,/width:2px/);
 assert.match(bars[bars.length-1]!,/transform:translateX\(-50%\)/);
});
test("N13 U11 full epoch window and discontinuities",async()=>{
 const dto=decodeTodayMinute(fixture(),"005930","J");
 const patch=todayIntradayPatch(dto);const intraday=patch.overlay.intraday!;
 assert.equal(intraday.points!.length,128);assert.equal(intraday.prevClose,null);
 assert.equal(intraday.points![126].volume,91144);assert.equal(intraday.points![127].volume,1534621);
 const plot=todayPlot(intraday.points!,intraday.today,(v)=>v/10000);
 assert.equal(plot.x(0),0);assert.equal(plot.x(127),100);assert.equal(plot.paths.length,2);assert.deepEqual(plot.singles,[127]);
 const sparse={...dto,candles:[dto.candles[0],dto.candles[2]],coverage_status:"partial" as const,window_status:"partial" as const};
 const part=todayIntradayPatch(sparse).overlay.intraday!;const partialPlot=todayPlot(part.points!,part.today,(v)=>v);
 assert.equal(partialPlot.paths.length,2);assert.ok(partialPlot.x(1)<2); // future full-window whitespace
 const volumes=sparse.candles.map((c)=>({...c,v:0}));assert.equal(todayIntradayPatch({...sparse,candles:volumes}).overlay.intraday!.vwap,null);
 const presentation={price:(n:number)=>String(n),qty:(n:number)=>String(n)} as MarketPresentation;
 const html=renderToStaticMarkup(createElement(DeskIntradayPanel,{presentation,data:{...part,points:[{...part.points![0],volume:0},{...part.points![1],volume:null}]}}));
 assert.match(html,/거래량 가중평균[(]3분 종가[)]/);assert.equal((html.match(/data-testid="today-volume"/g)||[]).length,1);assert.match(html,/height:0%/);assert.equal((html.match(/data-testid="today-single"/g)||[]).length,2);
 const originalFetch=globalThis.fetch;const calls:string[]=[];
 try{globalThis.fetch=(async(input)=>{calls.push(String(input));return new Response(JSON.stringify(dto),{status:200,headers:{"Content-Type":"application/json"}})}) as typeof fetch;
  const result=await krDeskLiveAdapter.fetchIntraday!({code:"005930",session:"J",timeframe:"3m"});
  assert.equal(result.overlay.intraday?.points?.length,128);assert.equal(calls.length,1);assert.match(calls[0],/window=today/);assert.doesNotMatch(calls[0],/limit|130|include_today/);
 }finally{globalThis.fetch=originalFetch;}
});

test("N13 U11 rejects cross-day epochs and inconsistent complete coverage",()=>{
 for(const family of ["all","window","expected_slots","source_slots","execution_windows","candles"]){
  const p=fixture();
  if(family==="all"||family==="window"){p.window.start_ts-=86400;p.window.end_ts-=86400;}
  for(const k of ["expected_slots","source_slots"])if(family==="all"||family===k)for(const s of p[k]){s.ts-=86400;s.ts_end-=86400;s.settled_at-=86400;}
  if(family==="all"||family==="execution_windows")for(const w of p.execution_windows){w.start_ts-=86400;w.end_ts-=86400;}
  if(family==="all"||family==="candles")for(const c of p.candles)c.ts-=86400;
  assert.throws(()=>decodeTodayMinute(p,"005930","J"),family);
 }
 for(const mutate of [
  (p:TodayMinuteResponse)=>{p.coverage.observed_count=0;p.coverage.missing_slots=[{ts:p.expected_slots[0].ts,reason:"missing_required_source_slot"}];},
  (p:TodayMinuteResponse)=>{p.coverage.required_count++;},
  (p:TodayMinuteResponse)=>{p.candles.pop();},
  (p:TodayMinuteResponse)=>{p.coverage.rejected_rows=[{ts:p.expected_slots[0].ts,source:"test",reason:"source_conflict"}];},
  (p:TodayMinuteResponse)=>{p.day_final=true;p.as_of="2026-09-04T00:00:30Z";},
 ]){const p=fixture();mutate(p);assert.throws(()=>decodeTodayMinute(p,"005930","J"));}
 const p=fixture();p.as_of="2026-09-04T00:00:30Z";p.data_as_of=null;p.candles=[{...p.candles[0],finality:"forming",capture_coverage:"partial"}];p.coverage={required_count:0,observed_count:0,missing_slots:[{ts:p.candles[0].ts,reason:"forming_capture_incomplete"}],rejected_rows:[]};p.coverage_status="partial";p.window_status="partial";p.day_final=false;p.current_bar_state="present";p.current_bar_ts=p.candles[0].ts;p.expected_bucket=p.candles[0].ts;
 assert.equal(decodeTodayMinute(p,"005930","J").coverage.missing_slots.length,1,"forming missing is not required minus observed");
});

test("N13 U11 server midnight cannot move later and includes request latency",()=>{
 const f=new TodayResponseFence();assert.equal(f.accept("2026-09-04T14:59:50Z","2026-09-04",100),true);
 assert.equal(f.accept("2026-09-04T14:59:58Z","2026-09-04",9500),true);
 assert.equal(f.delay(10100),0);assert.equal(f.expire(10100),true);
 assert.equal(f.accept("2026-09-04T14:59:59Z","2026-09-04",10200),false);
 const initial=new TodayResponseFence();assert.equal(initial.accept("2026-09-04T14:59:59Z","2026-09-04",1500,100),false);
 assert.equal(initial.accept("2026-09-04T15:00:01Z","2026-09-05",1600,1501),true);
 const advanced=new TodayResponseFence();assert.equal(advanced.accept("2026-09-04T14:59:50Z","2026-09-04",100),true);assert.equal(advanced.accept("2026-09-04T15:00:01Z","2026-09-05",200),true);assert.ok(advanced.delay(10100)>86000000,"confirmed new server day replaces the prior fence");
});

test("N13 U11 actual hook runner drops midnight and stale context replies",async()=>{
 // Execute the actual runDomain body with deterministic React/browser seams.
 // A copied reimplementation would not catch a missing pre-fetch timestamp.
 const source=readFileSync(new URL("./useDeskLiveData.ts",import.meta.url),"utf8");
 const start=source.indexOf("  const runDomain = useCallback(");
 const end=source.indexOf("\n  // 정식 경로",start);
 const js=ts.transpile(source.slice(start,end),{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.None});
 let mono=100;let context={code:"005930",session:"J"};let applied=0,failed=0;
 let held: { intraday: { points: { t: string; value: number; volume: number; ts: number; tradingDate: string }[]; prevClose: number; today: { tradingDate: string; status?: string } } } = {intraday:{points:[{t:"23:58",value:129,volume:1,ts:Date.parse("2026-09-04T14:58:00Z")/1000,tradingDate:"2026-09-04"}],prevClose:120,today:{tradingDate:"2026-09-04"}}};
 const pending:{resolve:(v:unknown)=>void;reject:(e:Error)=>void}[]=[];
 const timers=new Map<number,()=>void>();let timer=0;
 const browser={setTimeout:(fn:()=>void)=>{timers.set(++timer,fn);return timer;},clearTimeout:(id:number)=>timers.delete(id),setInterval:()=>1,clearInterval:()=>{},addEventListener:()=>{},removeEventListener:()=>{}};
 const doc={visibilityState:"visible",addEventListener:()=>{},removeEventListener:()=>{}};
 const create=new Function("domainScopeSession","useCallback","adapter","apply","fail","makeCtx","TodayResponseFence","responseStillCurrent","performance","window","document","HIDDEN_VISIBILITY_STATE","requestScope","deskDomainTimeoutMs","withDeskRequestTimeout","createMinuteAcquisition","DESK_HTTP_TIMEOUT_MS","lastRecordedIntradayPatch","retainLastIntraday","setOverlay",js+";return runDomain;");
 const runner=create(domainScopeSession, (f:unknown)=>f,{market:"kr",rules:KR_RULES,intervals:{}},()=>applied++,()=>failed++,()=>({...context}),TodayResponseFence,responseStillCurrent,{now:()=>mono},browser,doc,"hidden",
  {get current(){return {identity:context.code,session:context.session,chartIdentity:"fixture",executionIdentity:"fixture"};}},deskDomainTimeoutMs,withDeskRequestTimeout,createMinuteAcquisition,DESK_HTTP_TIMEOUT_MS,lastRecordedIntradayPatch,retainLastIntraday,(update:(prev: typeof held) => typeof held)=>{held=update(held)});
 const fetcher=()=>new Promise((resolve,reject)=>pending.push({resolve,reject}));
 const packet=(asOf:string,tradingDate:string)=>({overlay:{intraday:{today:{asOf,tradingDate}}}});
 const flush=()=>new Promise<void>(resolve=>setImmediate(resolve));
 const cleanup=runner("intraday",fetcher);
 mono=1500;pending.shift()!.resolve(packet("2026-09-04T14:59:59Z","2026-09-04"));await flush();
 assert.equal(applied,0);assert.equal(failed,0);assert.equal(held.intraday.points[0].value,129);assert.equal(held.intraday.prevClose,120);assert.equal(held.intraday.today.status,"last_recorded");assert.equal(pending.length,1,"one immediate next-day refresh");
 mono=1600;pending.shift()!.resolve(packet("2026-09-04T15:00:01Z","2026-09-05"));await flush();assert.equal(applied,1);
 cleanup();
 const cleanup2=runner("intraday",fetcher);context={code:"000660",session:"NX"};pending.shift()!.resolve(packet("2026-09-04T15:00:02Z","2026-09-05"));await flush();assert.equal(applied,1);cleanup2();
 const cleanup3=runner("intraday",fetcher);context={code:"005930",session:"J"};pending.shift()!.reject(new Error("late transport failure"));await flush();assert.equal(failed,0);cleanup3();
});
test("N13 U11 stale response midnight and history isolation",()=>{
 const fence=new TodayResponseFence();
 assert.equal(fence.accept("2026-09-04T14:59:59Z","2026-09-04",100),true);
 assert.equal(fence.delay(100),1000);assert.equal(fence.accept("2026-09-04T14:59:58Z","2026-09-04",101),false);
 assert.equal(fence.accept("2026-09-04T14:59:59Z","2026-09-04",900),true);assert.equal(fence.delay(900),200);
 const oldNow=Date.now;Date.now=()=>0;
 try{assert.equal(fence.expire(1100),true);assert.equal(fence.accept("2026-09-04T14:59:59Z","2026-09-04",1200),false);assert.equal(fence.accept("2026-09-04T15:00:00Z","2026-09-05",1201),true);}finally{Date.now=oldNow;}
 const history={recordedDates:["2026-09-03"],recorded:{"2026-09-03":[{t:"09:00",value:1}]}};
 const reset=resetTodayIntraday({...history,...todayIntradayPatch(decodeTodayMinute(fixture(),"005930","J")).overlay.intraday});
 assert.deepEqual(reset.recorded,history.recorded);assert.deepEqual(reset.recordedDates,history.recordedDates);assert.deepEqual(reset.points,[]);assert.equal(reset.vwap,null);assert.equal(reset.prevClose,null);assert.equal(reset.today,null);
 assert.throws(()=>decodeTodayMinute({candles:[],period:"3m"},"005930","J"));
 assert.throws(()=>decodeTodayMinute(fixture(),"005930","NX"));assert.throws(()=>decodeTodayMinute(fixture(),"000660","J"));
 const required=["schema_version","mode","symbol","market_session","venue","period","trading_date","timezone","as_of","data_as_of","window","calendar_state","calendar_basis","calendar_proof","calendar_axes","candle_slot_contract_sha256","source_generation","expected_slots","source_slots","execution_windows","candles","coverage_status","day_final","coverage","window_status","empty_kind","empty_reason","error","current_bar_state","current_bar_ts","expected_bucket"];
 for(const key of required){const bad=fixture();delete bad[key];assert.throws(()=>decodeTodayMinute(bad,"005930","J"),key);}
 for(const key of ["ts","ts_end","settled_at","kind","provenance","provider_partial_policies"]){const bad=fixture();delete bad.expected_slots[0][key];assert.throws(()=>decodeTodayMinute(bad,"005930","J"),key);}
 for(const key of ["ts","o","h","l","c","v","finality","capture_coverage","source"]){const bad=fixture();delete bad.candles[0][key];assert.throws(()=>decodeTodayMinute(bad,"005930","J"),key);}
 const bad=fixture();bad.candles[0].capture_coverage="guessed";assert.throws(()=>decodeTodayMinute(bad,"005930","J"));
});

test('empty today uses actual last-day 3m rows in either market, with same-day quote basis only', async () => {
 const {lastRecordedIntradayPatch,intradayQuoteBasis}=await import('./today-intraday');
 for(const zone of ['Asia/Seoul','America/New_York']) {
  const initial={overlay:{intraday:{points:[],vwap:null,prevClose:null}}};
  const rows=[{time:1794380400,open:120,high:130,low:119,close:129,volume:10,tradingDate:'2026-11-11'}, {time:1794380580,open:129,high:132,low:128,close:131,volume:20,tradingDate:'2026-11-11'}];
  const got=lastRecordedIntradayPatch(initial,rows,zone).overlay.intraday!;
  assert.equal(got.today?.status,'last_recorded');assert.equal(got.today?.tradingDate,'2026-11-11');assert.equal(got.points?.length,2);assert.equal(got.points?.[1].value,131);assert.equal(got.vwap,(129*10+131*20)/30);
  const quote={price:131,change:11,priceDate:'2026-11-11'} as NonNullable<Parameters<typeof intradayQuoteBasis>[1]>;
  assert.equal(intradayQuoteBasis(got,quote)?.prevClose,120);
  assert.equal(intradayQuoteBasis(got,{...quote,priceDate:'2026-11-12'})?.prevClose,null);
  assert.equal(lastRecordedIntradayPatch(initial,[],zone),initial);
 }
});

test('received points keep their source trading day when the server window is missing or later',async()=>{
 const {lastRecordedIntradayPatch}=await import('./today-intraday');
 for(const zone of ['Asia/Seoul','America/New_York']){
  const points=[{t:'19:50',value:129,ts:1794380400,volume:10,tradingDate:'2026-11-11'},{t:'19:53',value:131,ts:1794380580,volume:20,tradingDate:'2026-11-11'}];
  const got=lastRecordedIntradayPatch({overlay:{intraday:{points,vwap:null,prevClose:null,today:null}}},[],zone).overlay.intraday!;
  assert.equal(got.today?.tradingDate,'2026-11-11');assert.equal(got.today?.status,'last_recorded');assert.equal(got.points?.length,2);assert.equal(got.vwap,(129*10+131*20)/30);
 }
});


test('unconfirmed session attribution does not remove received price/volume from VWAP',async()=>{
 const {buildTodaySeriesPatch}=await import('./today-intraday');
 const patch=buildTodaySeriesPatch({points:[{t:'10:00',value:100,volume:10,attribution:'unconfirmed'},{t:'10:03',value:110,volume:20,attribution:'unconfirmed'}]});
 assert.equal(patch.overlay.intraday?.vwap,(100*10+110*20)/30);
 assert.equal(buildTodaySeriesPatch({points:[{t:'10:00',value:100,volume:null,attribution:'unconfirmed'}]}).overlay.intraday?.vwap,null);
});

/* WTS #103 — today 3m follows the shared first-page acquisition loop. */
function todayAcquisitionRunner(adapter: typeof krDeskLiveAdapter = krDeskLiveAdapter,
  overrides: Record<string, unknown> = {}) {
  const source=readFileSync(new URL("./useDeskLiveData.ts",import.meta.url),"utf8");
  const start=source.indexOf("  const runDomain = useCallback(");
  const end=source.indexOf("\n  // 정식 경로",start);
  assert.ok(start>0&&end>start);
  const js=ts.transpile(source.slice(start,end),{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.None});
  let context={code:"005930",session:"NX",timeframe:"3m"};
  type AppliedPatch = { overlay: { intraday?: { points?: unknown[]; today?: { tradingDate?: string } }; candleAuthority?: unknown }; acquisition?: { state?: string } };
  const applied:{domain:string;patch:AppliedPatch}[]=[], failures:unknown[]=[];
  const browser={
    setTimeout:(fn:()=>void,ms?:number)=>setTimeout(fn,ms) as unknown as number,
    clearTimeout:(id:number)=>clearTimeout(id as unknown as ReturnType<typeof setTimeout>),
    setInterval:()=>1, clearInterval:()=>{},
    requestAnimationFrame:(fn:()=>void)=>setImmediate(fn) as unknown as number,
    addEventListener:()=>{}, removeEventListener:()=>{},
  };
  const doc={visibilityState:"visible",addEventListener:()=>{},removeEventListener:()=>{}};
  const deps={
    domainScopeSession, useCallback:(f:unknown)=>f, adapter,
    apply:(domain:string,patch:AppliedPatch)=>applied.push({domain,patch}),
    fail:(_domain:string,error:unknown)=>failures.push(error),
    makeCtx:()=>({...context}), TodayResponseFence, responseStillCurrent, performance,
    window:browser, document:doc, HIDDEN_VISIBILITY_STATE:"hidden",
    requestScope:{get current(){return {identity:context.code,session:context.session,
      chartIdentity:context.timeframe,executionIdentity:"fixture",flowActive:true};}},
    deskDomainTimeoutMs, withDeskRequestTimeout, createMinuteAcquisition, DESK_HTTP_TIMEOUT_MS,
    lastRecordedIntradayPatch, retainLastIntraday, setOverlay:()=>{}, HistoryBackfillPending,
    getDeskHistorySeries:async()=>({officialCandles:[]}),
    errorMessage:(e:unknown)=>e instanceof Error?e.message:String(e),
    consumedMinuteIntent:{current:undefined}, hasDisplayedCandlesRef:{current:false},
    ...overrides,
  };
  const runner=new Function(...Object.keys(deps),js+";return runDomain;")(...Object.values(deps)) as
    (domain:string,fetcher:unknown)=>()=>void;
  return {runner, applied, failures, setContext:(next:typeof context)=>{context=next;}};
}
const flushTasks=async()=>{for(let i=0;i<200;i++)await new Promise<void>(r=>setTimeout(r,1));};
function todayWire() {
  const at=Date.now(), base=Math.floor(at/1000)-600;
  const tradingDate=new Intl.DateTimeFormat("en-CA",{timeZone:"Asia/Seoul",year:"numeric",month:"2-digit",day:"2-digit"}).format(new Date(at));
  const acquisition={contract:"minute_first_page_v1",acquisition_id:"acq",request_generation:1,
    api_authority_before:base,provider_calls_total:2,complete:true,pagination_complete:true,display_rows:[]};
  return {
    at, tradingDate,
    partial:{candles:[],cache_verified:false,empty_kind:"acquisition_partial",empty_reason:"불러오는 중",error:"",
      chart_acquisition:{...acquisition,state:"partial",revision:1,continuation:"c".repeat(64),
        provider_calls_total:1,complete:false,pagination_complete:false,deadline_ms:Math.floor(performance.now())+20000}},
    finished:{source:"history-cache:KIS",venue:"nxt",period:"3m",trading_date:tradingDate,as_of:new Date(at).toISOString(),
      window:{start_ts:base-3600,end_ts:base+3600},execution_windows:[],window_status:"partial",coverage_status:"partial",
      continuity:null,empty_kind:"",empty_reason:"",error:"",
      candles:[{ts:base,o:70000,h:70100,l:69900,c:70050,v:10},{ts:base+180,o:70050,h:70150,l:70000,c:70100,v:11}],
      chart_acquisition:{...acquisition,state:"finished",revision:2,continuation:null,
        deadline_ms:Math.floor(performance.now())+20000}},
    emptyDay:{source:"history-cache:KIS",venue:"nxt",period:"3m",trading_date:tradingDate,as_of:new Date(at).toISOString(),
      window:{start_ts:null,end_ts:null},execution_windows:[],window_status:"closed_day",coverage_status:"unavailable",
      continuity:null,empty_kind:"",empty_reason:"",error:"",candles:[],
      chart_acquisition:{...acquisition,state:"finished",revision:2,continuation:null,
        deadline_ms:Math.floor(performance.now())+20000}},
  };
}

test("WTS103 KR intraday follows partial -> continuation -> finished without polluting candleAuthority",async()=>{
  const wire=todayWire();
  const h=todayAcquisitionRunner();
  const calls:string[]=[];
  const original=globalThis.fetch;
  try{
    globalThis.fetch=(async(input:RequestInfo|URL)=>{
      const url=String(input);calls.push(url);
      if(calls.length===1){
        assert.match(url,/acquisition=first_page_v1/);assert.match(url,/request_generation=1/);assert.match(url,/request_id=/);
        assert.doesNotMatch(url,/continuation=/);
        return Response.json(wire.partial);
      }
      assert.match(url,new RegExp(`continuation=${"c".repeat(64)}`));
      return Response.json(wire.finished);
    }) as typeof fetch;
    const cleanup=h.runner("intraday",krDeskLiveAdapter.fetchIntraday);
    await flushTasks();cleanup();
    assert.deepEqual(h.failures,[]);
    assert.equal(calls.length,2,"a partial page must be continued, not failed");
    assert.equal(h.applied.length,1);
    const patch=h.applied[0].patch;
    assert.equal(patch.overlay.intraday?.points?.length,2);
    assert.equal(patch.overlay.intraday?.today?.tradingDate,wire.tradingDate);
    assert.equal(patch.overlay.candleAuthority,undefined,"intraday must not own the chart candle authority");
    assert.equal(patch.acquisition?.state,"finished");
  }finally{globalThis.fetch=original;}
});

test("WTS103 KR intraday discards a page that arrives after the symbol changes",async()=>{
  const wire=todayWire();
  const h=todayAcquisitionRunner();
  const calls:string[]=[];
  const original=globalThis.fetch;
  try{
    globalThis.fetch=(async(input:RequestInfo|URL)=>{
      const url=String(input);calls.push(url);
      if(calls.length===1)return Response.json(wire.partial);
      h.setContext({code:"000660",session:"NX",timeframe:"3m"});
      return Response.json(wire.finished);
    }) as typeof fetch;
    const cleanup=h.runner("intraday",krDeskLiveAdapter.fetchIntraday);
    await flushTasks();cleanup();
    assert.deepEqual(h.failures,[]);
    assert.equal(calls.length,2);
    assert.equal(h.applied.length,0,"a page for the previous symbol cannot replace the current view");
  }finally{globalThis.fetch=original;}
});

test("WTS103 finished today page without trading_date/as_of is still rejected",async()=>{
  const wire=todayWire();
  const original=globalThis.fetch;
  try{
    globalThis.fetch=(async()=>Response.json({...wire.finished,trading_date:undefined,as_of:undefined})) as typeof fetch;
    const acquisition={cancel:()=>{},read:(url:string,options:unknown,read:(u:string,o:unknown)=>Promise<unknown>)=>read(url,options)};
    await assert.rejects(krDeskLiveAdapter.fetchIntraday!({code:"005930",session:"NX",timeframe:"3m",
      minuteStartedAt:performance.now(),minuteAcquisition:acquisition} as never),/당일 분봉 거래일·기준시각 확인 불가/);
  }finally{globalThis.fetch=original;}
});

test("WTS103 cancel after the partial page posts the control and drops the continuation",async()=>{
  const wire=todayWire();
  const h=todayAcquisitionRunner();
  const gets:string[]=[];const cancels:{url:string;body:Record<string, unknown>}[]=[];
  let releaseSecond!:(r:Response)=>void;
  const second=new Promise<Response>(r=>{releaseSecond=r;});
  const original=globalThis.fetch;
  try{
    globalThis.fetch=(async(input:RequestInfo|URL,init?:RequestInit)=>{
      const url=String(input);
      if(url.includes("/api/markets/realtime/minute-candles/cancel")){
        cancels.push({url,body:JSON.parse(String(init?.body))});
        return Response.json({state:"cancelled",gate_closed:true,core_ack:true});
      }
      gets.push(url);
      return gets.length===1?Response.json(wire.partial):second;
    }) as typeof fetch;
    const cleanup=h.runner("intraday",krDeskLiveAdapter.fetchIntraday);
    for(let i=0;i<200&&gets.length<2;i++)await new Promise<void>(r=>setTimeout(r,1));
    assert.equal(gets.length,2,"the continuation was dispatched before the switch");
    h.setContext({code:"000660",session:"NX",timeframe:"3m"});
    cleanup();
    releaseSecond(Response.json(wire.finished));
    await flushTasks();
    assert.equal(cancels.length,1,"the tab switch must cancel the in-flight acquisition");
    assert.equal(cancels[0].body.request_id,new URL(gets[0],"http://desk.local").searchParams.get("request_id"));
    assert.equal(h.applied.length,0,"the continuation for the previous symbol is discarded");
    assert.deepEqual(h.failures,[]);
  }finally{globalThis.fetch=original;}
});

test("WTS103 empty today finalize stays inside the request budget and times out when delayed",async()=>{
  const wire=todayWire();
  const budgets:number[]=[];
  const bounded=(signal:AbortSignal,request:(s:AbortSignal)=>Promise<unknown>,budget:number)=>{
    budgets.push(budget);
    return withDeskRequestTimeout(signal,request,budgets.length===3?10:budget);
  };
  const adapter={...krDeskLiveAdapter,fetchSparkSeed:async()=>{
    await new Promise<void>(r=>setTimeout(r,60));
    return {seeds:{}};
  }};
  const h=todayAcquisitionRunner(adapter as typeof krDeskLiveAdapter,{withDeskRequestTimeout:bounded});
  const calls:string[]=[];
  const original=globalThis.fetch;
  try{
    globalThis.fetch=(async(input:RequestInfo|URL)=>{
      const url=String(input);calls.push(url);
      return Response.json(calls.length===1?wire.partial:wire.emptyDay);
    }) as typeof fetch;
    const cleanup=h.runner("intraday",adapter.fetchIntraday);
    for(let i=0;i<200&&h.failures.length===0;i++)await new Promise<void>(r=>setTimeout(r,1));
    cleanup();
    assert.equal(calls.length,2);
    assert.equal(budgets.length,3);
    assert.equal(budgets[2],DESK_HTTP_TIMEOUT_MS,"finalize asks for the shared 20s page budget");
    assert.equal(h.failures.length,1,"a delayed spark seed fallback must not hold inFlight forever");
    assert.match(String((h.failures[0] as Error).message),/10ms 안에 완료되지 않았습니다/);
    assert.equal(h.applied.length,0);
  }finally{globalThis.fetch=original;}
});

test("P0-3/P2-4 holiday prior-trading-day response is accepted and applied",async()=>{
  const fence=new TodayResponseFence();
  assert.equal(fence.accept("2026-12-19T19:10:40Z","2026-12-18",500,100),true);
  const remaining=fence.delay(500);
  assert.equal(remaining,100+Date.parse("2026-12-21T00:00:00+09:00")-Date.parse("2026-12-19T19:10:40Z")-500);
  assert.ok(remaining>0&&remaining<20*3600000,"holiday response waits for the next KST midnight instead of expiring on arrival");
  const presentation={id:"kr",price:(n:number)=>String(n),qty:(n:number)=>String(n)} as MarketPresentation;
  const html=renderToStaticMarkup(createElement(DeskIntradayPanel,{presentation,data:{points:[],today:{startTs:null,endTs:null,asOf:"2026-12-19T19:10:40Z",tradingDate:"2026-12-18",coverage:"complete",status:"available"}}}));
  assert.match(html,/data-testid="today-coverage-info"[^>]*>마지막 거래일 · 2026-12-18/);
  const source=readFileSync(new URL("./useDeskLiveData.ts",import.meta.url),"utf8");
  const start=source.indexOf("  const runDomain = useCallback(");
  const end=source.indexOf("\n  // 정식 경로",start);
  const js=ts.transpile(source.slice(start,end),{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.None});
  let mono=100;const context={code:"005930",session:"UN",timeframe:"3m"};
  const applied:{domain:string;patch:{overlay:{intraday:{points:unknown[];today:{asOf:string;tradingDate:string}}}}}[]=[];let failed=0;
  const pending:{resolve:(v:unknown)=>void;reject:(e:Error)=>void}[]=[];
  const timers=new Map<number,()=>void>();let timer=0;
  const browser={setTimeout:(fn:()=>void)=>{timers.set(++timer,fn);return timer;},clearTimeout:(id:number)=>timers.delete(id),setInterval:()=>1,clearInterval:()=>{},addEventListener:()=>{},removeEventListener:()=>{}};
  const doc={visibilityState:"visible",addEventListener:()=>{},removeEventListener:()=>{}};
  const create=new Function("domainScopeSession","useCallback","adapter","apply","fail","makeCtx","TodayResponseFence","responseStillCurrent","performance","window","document","HIDDEN_VISIBILITY_STATE","requestScope","deskDomainTimeoutMs","withDeskRequestTimeout","createMinuteAcquisition","DESK_HTTP_TIMEOUT_MS","lastRecordedIntradayPatch","retainLastIntraday","setOverlay",js+";return runDomain;");
  const runner=create(domainScopeSession,(f:unknown)=>f,{market:"kr",rules:KR_RULES,intervals:{}},(domain:string,patch:{overlay:{intraday:{points:unknown[];today:{asOf:string;tradingDate:string}}}})=>{applied.push({domain,patch});},()=>failed++,()=>({...context}),TodayResponseFence,responseStillCurrent,{now:()=>mono},browser,doc,"hidden",
    {get current(){return {identity:context.code,session:context.session,chartIdentity:context.timeframe,executionIdentity:"fixture"};}},deskDomainTimeoutMs,withDeskRequestTimeout,createMinuteAcquisition,DESK_HTTP_TIMEOUT_MS,lastRecordedIntradayPatch,retainLastIntraday,()=>{});
  const fetcher=()=>new Promise((resolve,reject)=>pending.push({resolve,reject}));
  const points=Array.from({length:232},(_,i)=>({t:`${String(9+Math.floor(i/20)).padStart(2,"0")}:${String((i%20)*3).padStart(2,"0")}`,value:70000+i,volume:10,ts:1797540000+i*180,tradingDate:"2026-12-18"}));
  const cleanup=runner("intraday",fetcher);
  mono=500;
  pending.shift()!.resolve({overlay:{intraday:{points,today:{startTs:points[0].ts,endTs:points[231].ts+180,asOf:"2026-12-19T19:10:40Z",tradingDate:"2026-12-18",coverage:"complete",status:"available"}}}});
  await new Promise<void>(resolve=>setImmediate(resolve));
  assert.equal(failed,0);
  assert.equal(applied.length,1,"holiday response is applied instead of being expired on arrival");
  assert.equal(applied[0].domain,"intraday");
  assert.equal(applied[0].patch.overlay.intraday.today.asOf,"2026-12-19T19:10:40Z");
  assert.equal(applied[0].patch.overlay.intraday.today.tradingDate,"2026-12-18");
  assert.equal(applied[0].patch.overlay.intraday.points.length,232);
  cleanup();
});

test("P0-3/P2-4 midnight fence rejects Friday late reply and accepts Saturday fallback",()=>{
  const fence=new TodayResponseFence();
  assert.equal(fence.accept("2026-12-18T14:59:50Z","2026-12-18",100),true);
  assert.equal(fence.expire(10100),true);
  assert.equal(fence.accept("2026-12-18T14:59:59Z","2026-12-18",10200),false);
  assert.equal(fence.accept("2026-12-18T15:00:01Z","2026-12-18",10300),true);
  assert.ok(fence.delay(10300)>86000000,"Saturday fallback waits for the next KST midnight");
});

test("P0-3/P2-4 open-day monotonic as_of and trading_date invariants still reject stale races",()=>{
  const fence=new TodayResponseFence();
  assert.equal(fence.accept("2026-12-21T00:05:00Z","2026-12-21",100),true);
  assert.equal(fence.accept("2026-12-20T23:55:00Z","2026-12-18",200),false);
  assert.equal(fence.accept("2026-12-21T00:06:00Z","2026-12-18",300),false);
  assert.equal(fence.accept("2026-12-21T00:04:00Z","2026-12-21",400),false);
});
