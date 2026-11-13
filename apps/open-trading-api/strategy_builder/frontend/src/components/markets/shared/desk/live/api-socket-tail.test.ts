import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import type { OverseasDeskChart } from "@/lib/api/overseas-market";
import { decodeChartObservation, type ChartObservation } from "@/lib/api/chart-observation";
import { socketTail } from "./api-socket-tail";
import { deskFormingRender, deskLiveTickUpdate, type DeskLiveSample } from "./forming-render";
import { minuteEstimateTooltip, minuteDisplayArrays } from "./minute-display-candles";
import { toDeskCandles } from "./us";
import type { DeskCandle } from "../types";

const chart = {
 symbol:"AAPL", period:"1m", requestGeneration:"request-2", authority:{state:"open"},
 apiObservation:{contract:"uc2_api_observation_v1",request_generation:2,api_authority_before:1200,completed_at:1215,provider_as_of:null,provider_as_of_reason:"provider_asof_unknown",sessions:[]},
 windows:[{session:"premarket",tradingDate:"2026-09-09",sessionStartTs:600,endTs:1800}],
} as unknown as OverseasDeskChart;
const tick: DeskLiveSample={code:"AAPL",requestGeneration:"request-2",tradeTs:1210,tsSec:1210,axis:"premarket",priceBasis:"raw",price:105,tradeVolume:2};
test("UC2 closed API minutes reject late socket and duplicate volume never merges",()=>{
 assert.equal(socketTail(chart,"AAPL","1m",null,{...tick,tradeTs:1199}),null);
 const api={time:1200,open:90,high:120,low:80,close:100,volume:999,origin:"ls"};
 const tail=socketTail(chart,"AAPL","1m",api,tick)!;
 assert.equal(tail.volume,2);assert.equal(tail.open,105);assert.equal(tail.high,105);
 assert.equal(tail.captureCoverage,"partial");
 assert.equal(socketTail(chart,"AAPL","1m",tail,tick),null);
 assert.equal(socketTail(chart,"AAPL","1m",tail,{...tick,tradeTs:1220,price:107,tradeVolume:3})!.volume,5);
});
test("UC4 corrected API OHLCV wins over stale final and no-trade receipts in chart and indicator input", () => {
 const boundary = 1800;
 const bar = {startTs:1740,open:101,high:131,low:100,close:130,volume:11,
   tradingDate:"2026-09-09",finality:"final",origin:"ls"} as Parameters<typeof toDeskCandles>[0][number];
 const observedRows = [{baseIndex:0,marketSession:"regular",attribution:"confirmed",reason:"raw_source_observation"}];
 for (const state of ["final", "no_trade"] as const) {
   const receipt = {ts:1740,tsEnd:1800,state,open:101,high:105,low:100,close:103,volume:9,
     tradingDate:"2026-09-09",marketSession:"regular",attribution:"confirmed",reason:"old_receipt",origin:"observed"};
   const deskChart = {...chart,apiObservation:{...chart.apiObservation!,api_authority_before:boundary},
     observedRows,rows:[receipt]} as unknown as OverseasDeskChart;
   const actual = toDeskCandles([bar],null,deskChart,"",true);
   assert.equal(actual.length,1);
   assert.deepEqual([actual[0].open,actual[0].high,actual[0].low,actual[0].close,actual[0].volume],
     [101,131,100,130,11]);
   assert.equal(minuteDisplayArrays(actual,deskChart.apiObservation,1).official[0].close,130);
 }
});
test("UC2 correction generations, session boundary and no backward socket minute",()=>{
 const tail=socketTail(chart,"AAPL","1m",null,tick)!;
 assert.equal(socketTail(chart,"AAPL","1m",tail,{...tick,requestGeneration:"request-1"}),null);
 assert.equal(socketTail(chart,"AAPL","1m",tail,{...tick,tradeTs:1800}),null);
 assert.equal(socketTail(chart,"AAPL","1m",{...tail,time:1260},tick),null);
 assert.equal(socketTail({...chart,authority:{...chart.authority,state:"closed"}},"AAPL","1m",tail,tick),null);
 const corrected={...chart,apiObservation:{...chart.apiObservation!,api_authority_before:1260,request_generation:3}};
 assert.equal(socketTail(corrected,"AAPL","1m",tail,tick),null);
 assert.equal(socketTail(corrected,"AAPL","1m",tail,{...tick,tradeTs:1265})!.volume,2);
});
test("UC2 decoder refuses false completion and retains all four session observations",()=>{
 const session={session:"premarket",trading_date:"2026-09-09",window_start:600,window_end:1200,first_trade_ts:660,reached_start:660,reached_end:1200,pagination_complete:true,session_start_reached:true,supply_policy_clear:true,parsing_ok:true,complete:true,reason:"api_observed",api_authority_before:1200,request_generation:2,provider_as_of:null,provider_as_of_reason:"provider_asof_unknown",completed_at:1215,observed_one_minute_count:2,verified_no_trade_count:0};
 const raw={...chart.apiObservation,sessions:["daytime","premarket","regular","after"].map(s=>({...session,session:s}))};
 assert.equal(decodeChartObservation(raw)?.sessions.length,4);
 assert.equal(decodeChartObservation({...raw,sessions:[{...session,parsing_ok:false}]}),null);
 assert.equal(decodeChartObservation({...raw,sessions:[{...session,verified_no_trade_count:1}]}),null);
});

test("UC5 3m/5m socket tail updates current and next buckets without recounting API minutes", () => {
 const api = (time:number, volume:number): DeskCandle => ({time,open:100,high:101,low:99,close:100,volume,
   tradingDate:"2026-09-09",marketSession:"premarket",attribution:"confirmed",evidenceState:"final",finality:"final"});
 const update = (minutes:number, boundary:number, rows:DeskCandle[], held:DeskCandle|null, tradeTs:number, tradeVolume:number) => {
   const selected = `${minutes}m`;
   const arrays = minuteDisplayArrays(rows,null,minutes);
   const observation = {...chart.apiObservation!,api_authority_before:boundary};
   const deskChart = {...chart,apiObservation:observation};
   return deskLiveTickUpdate({rows:arrays.official,held,
     render:deskFormingRender({rows:arrays.display,indicators:arrays.indicators,forming:null,timeframe:selected,theme:"light",market:"us"}),
     policy:"desk_all_sessions",candleAxis:null,deskChart,code:"AAPL",timeframe:selected,
     sample:{...tick,tradeTs,tsSec:tradeTs,tradeVolume,price:105+tradeVolume},theme:"light",market:"us"});
 };
 for (const [minutes,boundary,baseTime] of [[3,1140,1080],[5,1260,1200]]) {
   const rows=[api(baseTime,7)];
   const first=update(minutes,boundary,rows,null,boundary+10,2);
   assert.equal(first.kind,"update");
   if (first.kind!=="update") continue;
   assert.equal(first.bar.time,Math.floor(boundary/(minutes*60))*minutes*60);
   assert.equal(first.bar.volume,9,"closed API volume is seeded exactly once");
   const again=update(minutes,boundary,rows,first.bar,boundary+20,3);
   assert.equal(again.kind,"update");
   if (again.kind!=="update") continue;
   assert.equal(again.bar.volume,12);
   const nextTs=Math.floor(boundary/(minutes*60))*minutes*60+minutes*60+5;
   const next=update(minutes,boundary,rows,again.bar,nextTs,4);
   assert.equal(next.kind,"update");
   if (next.kind!=="update") continue;
   assert.equal(next.bar.volume,4,"next bucket cannot inherit the prior bucket");
   assert.equal(update(minutes,nextTs+60,rows,next.bar,nextTs,4).kind,"none","correction boundary rejects a late tick");
 }
});

test("UC5 estimate-only 5m bucket becomes mixed on its first and later socket trades", () => {
 const first = Date.parse("2026-09-09T13:34:00Z") / 1000;
 const boundary = first + 120; // 09:36 ET, inside the 09:35 bucket
 const real: DeskCandle[] = [{time:first,open:99,high:101,low:98,close:100,volume:7,
   tradingDate:"2026-09-09",marketSession:"regular",attribution:"confirmed",evidenceState:"final",finality:"final"}];
 const session = {session:"regular" as const,trading_date:"2026-09-09",window_start:first-240,window_end:boundary,
   first_trade_ts:first,reached_start:first,reached_end:first+60,pagination_complete:true,
   session_start_reached:true,supply_policy_clear:true,parsing_ok:true,complete:true,
   reason:"api_observed",api_authority_before:boundary,request_generation:2,provider_as_of:null,
   provider_as_of_reason:"provider_asof_unknown" as const,completed_at:boundary,observed_one_minute_count:1,
   verified_no_trade_count:0 as const};
 const observation: ChartObservation = {...chart.apiObservation!,api_authority_before:boundary,sessions:[session]};
 const deskChart = {...chart,apiObservation:observation,
   windows:[{session:"regular" as const,tradingDate:"2026-09-09",sessionStartTs:first-240,endTs:boundary+3600,
     calendarGeneration:"calendar",slotGeneration:"slot"}]};
 const arrays = minuteDisplayArrays(real,observation,5);
 const render = deskFormingRender({rows:arrays.display,indicators:arrays.indicators,forming:null,
   timeframe:"5m",theme:"light",market:"us"});
 const inferred = render.candles.at(-1)!;
 assert.equal(inferred.estimate,"no_trade_display");
 assert.equal(inferred.color,"transparent");
 const update = (held:DeskCandle|null, tradeTs:number, price:number, tradeVolume:number) =>
   deskLiveTickUpdate({rows:arrays.official,held,render,policy:"desk_all_sessions",candleAxis:null,
     deskChart,code:"AAPL",timeframe:"5m",theme:"light",market:"us",
     sample:{...tick,axis:"regular",tradeTs,tsSec:tradeTs,price,tradeVolume}});
 const firstTrade = update(null,boundary+10,105,2);
 assert.equal(firstTrade.kind,"update");
 if (firstTrade.kind!=="update") return;
 assert.deepEqual([firstTrade.bar.open,firstTrade.bar.high,firstTrade.bar.low,firstTrade.bar.close,firstTrade.bar.volume],
   [105,105,105,105,2],"inferred close must not seed actual OHLCV");
 assert.equal(firstTrade.bar.estimate,undefined,"official socket bar stays free of display metadata");
 assert.equal(firstTrade.candle.estimate,"contains_estimated_minutes");
 assert.equal(firstTrade.candle.estimatedMinuteCount,1);
 assert.notEqual(firstTrade.candle.color,"transparent");
 const crosshairRows = new Map(render.candles.map(row => [row.time,row]));
 crosshairRows.set(firstTrade.candle.time,firstTrade.candle);
 assert.equal(minuteEstimateTooltip(crosshairRows.get(firstTrade.candle.time)),
   "표시용 분봉 포함 1분 · 실거래 기준");
 const later = update(firstTrade.bar,boundary+20,107,3);
 assert.equal(later.kind,"update");
 if (later.kind!=="update") return;
 assert.deepEqual([later.bar.open,later.bar.high,later.bar.low,later.bar.close,later.bar.volume],
   [105,107,105,107,5]);
 assert.equal(later.candle.estimate,"contains_estimated_minutes");
 assert.equal(later.candle.estimatedMinuteCount,1);
 crosshairRows.set(later.candle.time,later.candle);
 assert.equal(minuteEstimateTooltip(crosshairRows.get(later.candle.time)),
   "표시용 분봉 포함 1분 · 실거래 기준");
});

test("UC5 first real trade replaces a 1m inferred bar with an ordinary bar", () => {
 const first = Date.parse("2026-09-09T13:34:00Z") / 1000;
 const boundary = first + 60;
 const real: DeskCandle[] = [{time:first,open:99,high:101,low:98,close:100,volume:7,
   tradingDate:"2026-09-09",marketSession:"regular",attribution:"confirmed",evidenceState:"final",finality:"final"}];
 const session = {session:"regular" as const,trading_date:"2026-09-09",window_start:first-240,window_end:boundary,
   first_trade_ts:first,reached_start:first,reached_end:boundary,pagination_complete:true,
   session_start_reached:true,supply_policy_clear:true,parsing_ok:true,complete:true,
   reason:"api_observed",api_authority_before:boundary,request_generation:2,provider_as_of:null,
   provider_as_of_reason:"provider_asof_unknown" as const,completed_at:boundary,observed_one_minute_count:1,
   verified_no_trade_count:0 as const};
 const observation: ChartObservation = {...chart.apiObservation!,api_authority_before:boundary,sessions:[session]};
 const arrays = minuteDisplayArrays(real,observation,1);
 // The API boundary can move into an already displayed estimate minute.
 const inferred = {...real[0],time:boundary,open:100,high:100,low:100,close:100,volume:0,
   estimate:"no_trade_display" as const,estimatedMinuteCount:1};
 const render = deskFormingRender({rows:[...arrays.display,inferred],indicators:arrays.indicators,
   forming:null,timeframe:"1m",theme:"light",market:"us"});
 const result = deskLiveTickUpdate({rows:arrays.official,held:null,render,policy:"desk_all_sessions",
   candleAxis:null,deskChart:{...chart,apiObservation:observation,
     windows:[{session:"regular",tradingDate:"2026-09-09",sessionStartTs:first-240,endTs:boundary+3600,
       calendarGeneration:"calendar",slotGeneration:"slot"}]},
   code:"AAPL",timeframe:"1m",theme:"light",market:"us",
   sample:{...tick,axis:"regular",tradeTs:boundary+10,tsSec:boundary+10,price:105,tradeVolume:2}});
 assert.equal(result.kind,"update");
 if (result.kind!=="update") return;
 assert.equal(result.candle.estimate,undefined);
 assert.equal(result.candle.estimatedMinuteCount,undefined);
 assert.equal(result.candle.color,undefined);
 assert.equal(minuteEstimateTooltip(result.candle),null);
});

test("UC5 boundary receipt never seeds 1m or 5m socket OHLCV, including after correction", () => {
 const boundary = Date.parse("2026-09-09T13:36:00Z") / 1000;
 const apiBar = {startTs:boundary-60,open:98,high:101,low:97,close:100,volume:7,
   tradingDate:"2026-09-09",finality:"final",origin:"ls"} as Parameters<typeof toDeskCandles>[0][number];
 const makeChart = (generation:number, state:"final"|"forming") => ({
   ...chart,period:"1m",requestGeneration:`request-${generation}`,
   apiObservation:{...chart.apiObservation!,request_generation:generation,api_authority_before:boundary},
   windows:[{session:"regular" as const,tradingDate:"2026-09-09",sessionStartTs:boundary-360,endTs:boundary+3600}],
   observedRows:[{baseIndex:0,marketSession:"regular",attribution:"confirmed",reason:"raw_source_observation"}],
   rows:[{ts:boundary,tsEnd:boundary+60,state,open:100,high:105,low:100,close:105,
     volume:9,tradingDate:"2026-09-09",marketSession:"regular",attribution:"confirmed",
     reason:"verified_prefix",origin:"observed"}],
 }) as unknown as OverseasDeskChart;
 const update = (minutes:number, deskChart:OverseasDeskChart, held:DeskCandle|null, offset:number, volume:number) => {
   const real = toDeskCandles([apiBar],null,deskChart,"",true);
   assert.deepEqual(real.map(row => [row.time,row.volume]),[[boundary-60,7]],
     "the current receipt is not an API-authority minute");
   const arrays = minuteDisplayArrays(real,deskChart.apiObservation,minutes);
   const timeframe = `${minutes}m`;
   return deskLiveTickUpdate({rows:arrays.official,held,
     render:deskFormingRender({rows:arrays.display,indicators:arrays.indicators,forming:null,
       timeframe,theme:"light",market:"us"}),
     policy:"desk_all_sessions",candleAxis:null,deskChart,code:"AAPL",timeframe,
     sample:{...tick,axis:"regular",requestGeneration:deskChart.requestGeneration,
       tradeTs:boundary+offset,tsSec:boundary+offset,price:105+offset/10,tradeVolume:volume},
     theme:"light",market:"us"});
 };
 for (const minutes of [1,5]) for (const state of ["final","forming"] as const) {
   const initial = makeChart(2,state);
   const first = update(minutes,initial,null,10,2);
   assert.equal(first.kind,"update");
   if (first.kind!=="update") continue;
   assert.equal(first.bar.volume,minutes===1?2:9);
   assert.equal(first.bar.open,minutes===1?106:98);
   const second = update(minutes,initial,first.bar,20,3);
   assert.equal(second.kind,"update");
   if (second.kind!=="update") continue;
   assert.equal(second.bar.volume,minutes===1?5:12,"socket volume accumulates once");
   const corrected = update(minutes,makeChart(3,state),second.bar,30,4);
   assert.equal(corrected.kind,"update");
   if (corrected.kind!=="update") continue;
   assert.equal(corrected.bar.volume,minutes===1?4:11,"a new generation drops the old socket tail");
 }
});
