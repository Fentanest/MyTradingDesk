/** U9 synthetic source DTOs: no live provider/prefix evidence is invented. */
import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { dateEpoch, domesticMinuteEpoch, epochSeconds, domesticDateRange, formatIndexTime, normalizeTimeline, IndexSeriesUnavailable } from "@/lib/boards/index-series";
import { buildOverlayPoints } from "./overlay-points";
import { toChartRows, toLineData } from "./overlay-points";
import { MAJOR_INDICES, fetchDomesticTile, fetchDomesticDailySeries, fetchOverseasTile, fetchOverseasDailySeries, fetchCachedIndexSeries, fetchSectorSeries } from "@/lib/boards/indices-data";
import { indexChartPointsToCloses } from "@/components/markets/shared/desk/live/relative-strength";
import { fetchRelativeStrengthIndex } from "@/components/markets/shared/desk/live/relative-strength-source";

const kr = {stck_bsop_date:"20260903",bsop_hour:"153000",bstp_nmix_prpr:"102",bstp_nmix_oprc:"100",bstp_nmix_hgpr:"103",bstp_nmix_lwpr:"99",cntg_vol:"0",acml_vol:"100"};
const krResponse = (rows:unknown[]) => ({status:"success",data:{freshness:"fresh",chart_freshness:"fresh",chart_data_as_of:"20260903",chart_expected_data_as_of:"20260904",live_quote:{bstp_nmix_prpr:"999",bstp_nmix_prdy_vrss:"2",bstp_nmix_prdy_ctrt:"0.2"},output2:rows}});
const usQuote = { data: { t3521OutBlock: { close: "102", date: "20260903", sign: "2", change: "2", diff: "2" } } };
const us = (ts:unknown) => ({ts,open:100,high:103,low:99,close:102,volume:0});
async function mock<T>(response:(url:string)=>unknown|Promise<unknown>, run:()=>Promise<T>):Promise<T> {
 const prior=globalThis.fetch;
 globalThis.fetch=(async (input)=>new Response(JSON.stringify(await response(String(input))),{status:200,headers:{"content-type":"application/json"}})) as typeof fetch;
 try{return await run()}finally{globalThis.fetch=prior}
}

test("U9 source timestamps remain absolute in all host timezones",()=>{
 assert.equal(domesticMinuteEpoch("20260903","153000"),Date.parse("2026-09-03T06:30:00Z")/1000);
 assert.equal(epochSeconds("1788449400"),1788449400);
 for(const period of ["D","W","M","Y"]) assert.equal(dateEpoch("20260903"),Date.parse("2026-09-03T00:00:00Z")/1000,period);
 assert.deepEqual(domesticDateRange(Date.parse("2026-09-06T16:00:00Z"),1),["20250907","20260907"]);
 assert.deepEqual(domesticDateRange(Date.parse("2024-02-29T03:00:00Z"),1),["20230228","20240229"]);
 assert.equal(formatIndexTime(domesticMinuteEpoch("20260903","153000"),false,"kr"),"15:30");
 assert.equal(formatIndexTime(Date.parse("2026-09-03T13:30:00Z")/1000,false,"us"),"09:30");
});

test("U9 rejects overflow dates/clocks, unsafe/nonfinite/millisecond timestamps",()=>{
 for(const d of ["20260229","20261301","20260431","00000101","2026-09-03"]) assert.throws(()=>dateEpoch(d),/지수 데이터 오류/);
 for(const t of ["240000","126000","120060","93000",null]) assert.throws(()=>domesticMinuteEpoch("20260903",t));
 for(const n of [NaN,Infinity,1.5,Number.MAX_SAFE_INTEGER+1,1788449400000,"1788449400.5","15:30",null]) assert.throws(()=>epochSeconds(n));
});

test("U9 zero/one/reverse/duplicates preserve real timestamps at chart boundary",()=>{
 const a={time:1788449400,value:102,open:100,high:103,low:99,close:102,volume:0};
 assert.deepEqual(buildOverlayPoints([]),[]);
 assert.deepEqual(toLineData([a],false),[{time:a.time,value:102}]);
 assert.equal(toChartRows([a],false)[0].time,a.time);
 const b={...a,time:a.time+60,value:104,close:104,high:105};
 assert.deepEqual(buildOverlayPoints([b,a,{...a,label:"different display label"}]).map(p=>p.time),[a.time,b.time]);
 for(const fn of [(x:typeof a[])=>buildOverlayPoints(x),(x:typeof a[])=>toChartRows(x,false),(x:typeof a[])=>toLineData(x,false)]) assert.throws(()=>fn([a,{...a,volume:1}]),/충돌/);
 assert.throws(()=>normalizeTimeline([{value:NaN,time:a.time}],p=>p.time));
});

test("U9 actual domestic decoder keeps server Sep3 and live quote despite chart error",async()=>{
 await mock(()=>krResponse([kr]),async()=>{
  const p=await fetchDomesticTile(MAJOR_INDICES[0]);assert.equal(p.price,999);assert.equal(p.quoteSource,"live");assert.equal(p.chartDataAsOf,"20260903");assert.equal(p.points[0].timestamp,domesticMinuteEpoch("20260903","153000"));assert.equal(p.points[0].volume,0);
 });
 for(const rows of [[{...kr,stck_bsop_date:"20260230"}],[kr,{...kr,bstp_nmix_prpr:"200"}],[]]) await mock(()=>krResponse(rows),async()=>{
  const p=await fetchDomesticTile(MAJOR_INDICES[0]);assert.equal(p.price,999);assert.equal(p.points.length,0);if(rows.length)assert.match(p.chartError!,/지수 데이터 오류/);
 });
});

test("SW-P14 native periods keep UTC dates and US Y requests the server annual contract",async()=>{
 await mock(()=>krResponse([kr]),async()=>{for(const p of ["D","W","M","Y"] as const)assert.equal((await fetchDomesticDailySeries("0001",undefined,p))[0].timestamp,dateEpoch("20260903"));});
 let calls=0;
 await mock(()=>{calls++;return {source:"candle-store",candles:[us(dateEpoch("20260903"))]}},async()=>{
  for(const p of ["D","W","M"] as const)assert.equal((await fetchOverseasDailySeries("SPX",undefined,p))[0].timestamp,dateEpoch("20260903"));
  assert.equal(calls,3); await fetchOverseasDailySeries("SPX",undefined,"Y"); assert.equal(calls,4);
 });
});

test("U9 US numeric/string epoch, final stored date and conflicting duplicate errors",async()=>{
 const ts=Date.parse("2026-09-03T13:30:00Z")/1000;
 await mock(url=>url.includes("index-quote") ? usQuote : ({candles:[us(ts+900),us(String(ts)),us(ts)]}),async()=>{const p=await fetchOverseasTile(MAJOR_INDICES[3]);assert.equal(p.quoteSource,"observed");assert.equal(p.chartDataAsOf,"20260903");assert.deepEqual(p.points.map(x=>x.timestamp),[ts,ts+900]);});
 await mock(url=>url.includes("index-quote") ? usQuote : ({candles:[us(ts),{...us(ts),volume:1}]}),async()=>{await assert.rejects(fetchOverseasTile(MAJOR_INDICES[3]),/충돌/);});
});

test("U9 shared promise cache keeps normalized mode/failure/force replacement",async()=>{
 const def={...MAJOR_INDICES[3],code:"U9CACHE"};let calls=0;
 await mock(()=>{calls++;return {candles:[us(dateEpoch("20260903"))]}},async()=>{
  const first=fetchCachedIndexSeries(def,"D");assert.equal(fetchCachedIndexSeries(def,"D","prod"),first);await first;assert.equal(calls,1);
  const forced=fetchCachedIndexSeries(def,"D","prod",{force:true});assert.notEqual(forced,first);assert.equal(fetchCachedIndexSeries(def,"D"),forced);await forced;assert.equal(calls,2);
 });
 const bad={...def,code:"U9BAD"};calls=0;
 await mock(()=>{calls++;return {unavailable:true}},async()=>{const first=fetchCachedIndexSeries(bad,"D");await assert.rejects(first);const second=fetchCachedIndexSeries(bad,"D","prod");assert.equal(second,first);await assert.rejects(second);assert.equal(calls,1);});
});

test("U9 RS consumes numeric epochs and preserves close-only Y fallback",async()=>{
 const time=dateEpoch("20260903");assert.deepEqual(indexChartPointsToCloses([{timestamp:time,close:102}]),[{time,close:102}]);
 await mock(url=>{assert.match(url,/timeframe=1d/);return {candles:[us(dateEpoch("20250903")),{...us(time),close:104}]};},async()=>{
  const rs=await fetchRelativeStrengthIndex("spx","Y");assert.equal(rs.points.length,2);assert.match(rs.note!,/일봉 달력 재집계/);assert.equal(rs.points.at(-1)!.close,104);
 });
});


test("U9 sector stored-day selection preserves metadata and rejects corrupt history",async()=>{
 await mock(()=>krResponse([kr,{...kr,stck_bsop_date:"20260902"}]),async()=>{
  const points=await fetchSectorSeries("002","intraday");assert.equal(points.length,1);assert.equal(points[0].timestamp,domesticMinuteEpoch("20260903","153000"));
 });
 await mock(()=>krResponse([kr,{...kr,stck_bsop_date:"20260230"}]),async()=>{await assert.rejects(fetchSectorSeries("002","intraday"),/지수 데이터 오류/)});
 await mock(()=>({...krResponse([kr]),data:{...krResponse([kr]).data,chart_freshness:"unavailable",chart_stale_reason:"synthetic gap"}}),async()=>{await assert.rejects(fetchSectorSeries("002","intraday"),/synthetic gap/)});
});


test("U9 preserves actual overseas stale_reason independently from unavailable",async()=>{
 await mock(url=>url.includes("index-quote") ? usQuote : ({candles:[us(1788449400)],stale:true,stale_reason:"synthetic retained store failure"}),async()=>{
  const tile=await fetchOverseasTile(MAJOR_INDICES[3]);assert.equal(tile.chartFreshness,"stale");assert.equal(tile.chartStaleReason,"synthetic retained store failure");
 });
 await mock(()=>({candles:[us(dateEpoch("20260903"))],stale:true,stale_reason:"synthetic retained store failure"}),async()=>{await assert.rejects(fetchOverseasDailySeries("SPX"),/synthetic retained store failure/)});
});


test("domestic display rows keep their points; only the server freshness decides the current label", async () => {
 const metadata={...krResponse([]).data,output2:undefined,output:[],display_bars:[kr],chart_cache_verified:false,chart_cache_health:"unverified",chart_intraday_verified:false,chart_freshness:"stale"};
 await mock(()=>({data:metadata}),async()=>{
  const p=await fetchDomesticTile(MAJOR_INDICES[0]);assert.equal(p.points.length,1);assert.equal(p.chartCurrent,false);assert.equal(p.chartDataAsOf,"20260903");
 });
 await mock(()=>({data:{...metadata,display_bars:[],output:[kr],chart_cache_verified:true,chart_cache_health:"healthy",chart_intraday_verified:true,chart_freshness:"fresh",chart_expected_data_as_of:"20260903"}}),async()=>{
  const p=await fetchDomesticTile(MAJOR_INDICES[0]);assert.equal(p.points.length,1);assert.equal(p.chartCurrent,true);
 });
});

test("SW-P14-F2 fresh and retained US displays keep the same dates; automatic daily reader rejects stale", async () => {
 const candle=us(dateEpoch("20260903"));
 await mock(url=>url.includes("index-quote")?usQuote:{candles:[],display_bars:[candle],stale:true,unavailable:true,stale_reason:"supply failed"},async()=>{
  const tile=await fetchOverseasTile(MAJOR_INDICES[3]);assert.equal(tile.points.length,1);assert.equal(tile.chartFreshness,"stale");
  await assert.rejects(fetchOverseasDailySeries("SPX"),e=>e instanceof IndexSeriesUnavailable && e.displayPoints.length===1 && e.displayPoints[0].timestamp===candle.ts);
 });
 await mock(()=>({candles:[candle]}),async()=>assert.equal((await fetchOverseasDailySeries("SPX"))[0].timestamp,candle.ts));
});

test("SW-P14-F2 HTTP business no-data is distinct from transport failure", async () => {
 const prior=globalThis.fetch;
 try {
  for(const status of ["no_data","query_failed"]) {
   globalThis.fetch=(async input=>new Response(JSON.stringify(String(input).includes("index-quote")?usQuote:{unavailable:true,series_status:status,candles:[]}),{status:String(input).includes("index-quote")?200:503,headers:{"content-type":"application/json"}})) as typeof fetch;
   const p=await fetchOverseasTile(MAJOR_INDICES[3]);assert.equal(p.points.length,0);
   if(status==="no_data")assert.equal(p.chartError,"공급사 분봉 미제공 · 일봉을 선택하세요");else assert.match(p.chartError!,/지수 시계열/);
  }
 } finally {globalThis.fetch=prior;}
});

test("SW-P14-F2 KIS category responses retain four-digit rows in the requested market only", async () => {
 const { fetchSectorRows, SECTOR_GROUPS }=await import("@/lib/boards/indices-data");
 for(const [i,code,root] of [[0,"0005","001"],[1,"1006","301"],[2,"2007","101"]] as const) {
  const row={bstp_cls_code:code,root,hts_kor_isnm:"업종",bstp_nmix_prpr:"102",bstp_nmix_prdy_ctrt:"1"};
  await mock(()=>({detail_price_status:"available",output2:[row,{...row,bstp_cls_code:"002"},{...row,root:"wrong"},{...row,bstp_cls_code:SECTOR_GROUPS[i].rootCode}]}),async()=>{
   const r=await fetchSectorRows(SECTOR_GROUPS[i]);assert.equal(r.detailPriceStatus,"available");assert.deepEqual(r.rows.map(r=>r.code),[code]);
  });
 }
});


test("domestic weekly: cache verification does not control received points or freshness", async () => {
 for (const [verified, freshness] of [[true, "fresh"], [false, "fresh"], [true, "stale"], [false, "stale"]] as const) {
  await mock(() => ({status:"success", data:{output2:[kr], freshness, cache_verified:verified, cache_health:"provider_not_provided",history_partial:verified && freshness === "stale"}}), async () => {
   if (freshness === "fresh") {
    assert.equal((await fetchDomesticDailySeries("0001",undefined,"W")).length, 1);
    return;
   }
   await assert.rejects(fetchDomesticDailySeries("0001",undefined,"W"), e =>
    e instanceof IndexSeriesUnavailable && e.displayPoints.length === 1
      && e.message === "국내 지수 기간봉이 최신 확정 거래일을 충족하지 못했습니다.");
  });
 }
});
