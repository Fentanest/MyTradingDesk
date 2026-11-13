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
import { withDeskRequestTimeout, deskDomainTimeoutMs } from "./request-timeout";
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
 let held:any={intraday:{points:[{t:"23:58",value:129,volume:1,ts:Date.parse("2026-09-04T14:58:00Z")/1000,tradingDate:"2026-09-04"}],prevClose:120,today:{tradingDate:"2026-09-04"}}};
 const pending:{resolve:(v:unknown)=>void;reject:(e:Error)=>void}[]=[];
 const timers=new Map<number,()=>void>();let timer=0;
 const browser={setTimeout:(fn:()=>void)=>{timers.set(++timer,fn);return timer;},clearTimeout:(id:number)=>timers.delete(id),setInterval:()=>1,clearInterval:()=>{},addEventListener:()=>{},removeEventListener:()=>{}};
 const doc={visibilityState:"visible",addEventListener:()=>{},removeEventListener:()=>{}};
 const create=new Function("domainScopeSession","useCallback","adapter","apply","fail","makeCtx","TodayResponseFence","responseStillCurrent","performance","window","document","HIDDEN_VISIBILITY_STATE","requestScope","deskDomainTimeoutMs","withDeskRequestTimeout","lastRecordedIntradayPatch","retainLastIntraday","setOverlay",js+";return runDomain;");
 const runner=create(domainScopeSession, (f:unknown)=>f,{market:"kr",rules:KR_RULES,intervals:{}},()=>applied++,()=>failed++,()=>({...context}),TodayResponseFence,responseStillCurrent,{now:()=>mono},browser,doc,"hidden",
  {get current(){return {identity:context.code,session:context.session,chartIdentity:"fixture",executionIdentity:"fixture"};}},deskDomainTimeoutMs,withDeskRequestTimeout,lastRecordedIntradayPatch,retainLastIntraday,(update:any)=>{held=update(held)});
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
  const quote={price:131,change:11,priceDate:'2026-11-11'} as any;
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
