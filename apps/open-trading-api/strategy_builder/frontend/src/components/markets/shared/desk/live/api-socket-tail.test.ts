import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { decodeDeskChart, type OverseasDeskChart, type OverseasLsChartBar } from "@/lib/api/overseas-market";
import { decodeChartObservation, decodeNativeBucketObservation, type ChartObservation } from "@/lib/api/chart-observation";
import { socketTail } from "./api-socket-tail";
import { chartTicksForBatch } from "./chart-tick-batch";
import { projectMinuteDisplay } from "./chart-projection";
import { deskFormingRender, deskLiveTickUpdate, type DeskLiveSample } from "./forming-render";
import { minuteEstimateTooltip, minuteDisplayArrays } from "./minute-display-candles";
import { toDeskCandles } from "./us";
import type { DeskCandle } from "../types";
import type { DeskLiveQuoteFrame } from "./types";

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

test("direct 5m/60m socket tail uses the native anchor and cannot merge an API-owned bucket", () => {
  const anchor = Date.parse("2026-11-12T14:00:00Z") / 1000;
  for (const minutes of [5, 60]) {
    const span = minutes * 60;
    const period = `${minutes}m`;
    const base: DeskCandle = {time:anchor-span,open:90,high:120,low:80,close:100,volume:999,origin:"ls"};
    const nativeBucketObservation = {
      contract:"uc2_native_bucket_observation_v1", period_minutes:minutes, request_generation:7,
      in_progress_bucket_start:base.time, socket_authority_from:anchor, last_api_bucket_start:base.time,
      completed_at:anchor, provider_as_of:null, provider_as_of_reason:"provider_asof_unknown",
    } as const;
    const view: OverseasDeskChart = {
      ...chart, period, nativeBucketObservation, apiObservation:{...chart.apiObservation!,api_authority_before:anchor-60},
      windows:[{...chart.windows![0],sessionStartTs:base.time,endTs:anchor+3*span}],
    };
    assert.equal(socketTail(view,"AAPL",period,null,{...tick,tradeTs:anchor-1},base),null,period);
    assert.equal(socketTail(view,"AAPL",period,null,{...tick,tradeTs:anchor+5},{...base,time:anchor}),null,period);
    assert.equal(socketTail({...view,nativeBucketObservation:null},"AAPL",period,null,{...tick,tradeTs:anchor+5},base),null,period);

    // Both observations are present. The 1m boundary would reject this trade.
    const laterApi = {...view,apiObservation:{...view.apiObservation!,api_authority_before:anchor+120}};
    const first = socketTail(laterApi,"AAPL",period,null,{...tick,tradeTs:anchor+5},base);
    assert.ok(first,period);
    assert.deepEqual([first.time,first.open,first.high,first.low,first.close,first.volume], [anchor,105,105,105,105,2]);
    assert.equal(first.origin,"socket_partial");
    assert.equal(first.socketGeneration,7);
    assert.equal(socketTail(laterApi,"AAPL",period,first,{...tick,tradeTs:anchor+5},base),null);
    const second = socketTail(laterApi,"AAPL",period,first,{...tick,tradeTs:anchor+10,price:107,tradeVolume:3},base);
    assert.ok(second,period);
    assert.deepEqual([second.time,second.open,second.high,second.low,second.close,second.volume], [anchor,105,107,105,107,5]);

    const next = socketTail(laterApi,"AAPL",period,second,{...tick,tradeTs:anchor+span+5,price:101,tradeVolume:4},base);
    assert.ok(next,period);
    assert.deepEqual([next.time,next.open,next.volume], [anchor+span,101,4]);
  }
});

for (const minutes of [5, 60]) {
  test(`direct ${minutes}m socket tail preserves OHLCV from one trade batch`, () => {
    const anchor = Date.parse("2026-11-12T15:00:00Z") / 1000;
    const span = minutes * 60;
    const period = `${minutes}m`;
    const view: OverseasDeskChart = {
      ...chart, period,
      nativeBucketObservation: {
        contract: "uc2_native_bucket_observation_v1", period_minutes: minutes,
        request_generation: 7, in_progress_bucket_start: anchor - span,
        socket_authority_from: anchor, last_api_bucket_start: anchor - span,
        completed_at: anchor, provider_as_of: null, provider_as_of_reason: "provider_asof_unknown",
      },
      windows: [{ ...chart.windows![0], session: "regular", tradingDate: "2026-11-12",
        sessionStartTs: anchor - 1800, endTs: anchor + span }],
    };
    const frames: DeskLiveQuoteFrame[] = [
      [5, 105, 2, 1002], [10, 112, 3, 1005], [15, 101, 1, 1006], [20, 108, 3, 1009],
    ].map(([offset, price, tradeVolume, accVolume]) => ({
      code: "AAPL", price, tradeVolume, accVolume, change: 0, changeRate: 0,
      open: null, high: null, low: null, strength: null, tradeTime: "",
      ts: (anchor + offset) * 1000, tradeTs: anchor + offset,
      tradingDate: "2026-11-12", axis: "regular", priceBasis: "raw",
    }));
    const trades = chartTicksForBatch(frames, period, view.requestGeneration, true);
    let held: DeskCandle | null = null;
    for (const trade of trades) {
      held = socketTail(view, "AAPL", period, held, { ...trade, tsSec: trade.ts / 1000 });
      assert.ok(held);
    }
    assert.ok(held);
    assert.equal(held.time, anchor);
    assert.deepEqual([held.open, held.high, held.low, held.close, held.volume], [105, 112, 101, 108, 9]);
    assert.deepEqual(trades.map(({tradeTs, price, tradeVolume}) => [tradeTs, price, tradeVolume]),
      frames.map(({tradeTs, price, tradeVolume}) => [tradeTs, price, tradeVolume]));
  });
}

test("UC5 direct 5m gap stays display-only while the next socket bucket uses actual trades", () => {
 const first = Date.parse("2026-09-09T13:30:00Z") / 1000;
 const boundary = first + 900;
 const real: DeskCandle[] = [first,first+600].map(time => ({time,open:99,high:101,low:98,close:100,volume:7,
   tradingDate:"2026-09-09",marketSession:"regular",attribution:"confirmed",evidenceState:"final",finality:"final"}));
 const session = {session:"regular" as const,trading_date:"2026-09-09",window_start:first,window_end:boundary,
   first_trade_ts:first,reached_start:first,reached_end:boundary,pagination_complete:true,
   session_start_reached:true,supply_policy_clear:true,parsing_ok:true,complete:true,
   reason:"api_observed",api_authority_before:boundary,request_generation:2,provider_as_of:null,
   provider_as_of_reason:"provider_asof_unknown" as const,completed_at:boundary,observed_one_minute_count:2,
   verified_no_trade_count:0 as const};
 const observation: ChartObservation = {...chart.apiObservation!,api_authority_before:boundary,sessions:[session]};
 const deskChart: OverseasDeskChart = {...chart,period:"5m",apiObservation:observation,
   nativeBucketObservation:{contract:"uc2_native_bucket_observation_v1",period_minutes:5,request_generation:3,
     in_progress_bucket_start:first+600,socket_authority_from:boundary,last_api_bucket_start:first+600,
     completed_at:boundary,provider_as_of:null,provider_as_of_reason:"provider_asof_unknown"},
   windows:[{session:"regular",tradingDate:"2026-09-09",sessionStartTs:first,endTs:boundary+3600,
     calendarGeneration:"calendar",slotGeneration:"slot"}]};
 const arrays = projectMinuteDisplay({rows:real,observation,minutes:5,native:true});
 const render = deskFormingRender({rows:arrays.display,indicators:arrays.indicators,forming:null,
   timeframe:"5m",theme:"light",market:"us"});
 const inferred = render.candles.find(row => row.time === first+300)!;
 assert.equal(inferred.estimate,"no_trade_display");
 assert.equal(inferred.color,"transparent");
 assert.equal(minuteEstimateTooltip(inferred),"무거래 · 표시용 분봉 · 지표에서 제외");
 const update = (held:DeskCandle|null, tradeTs:number, price:number, tradeVolume:number) =>
   deskLiveTickUpdate({rows:arrays.official,held,render,policy:"desk_all_sessions",candleAxis:null,
     deskChart,code:"AAPL",timeframe:"5m",theme:"light",market:"us",
     sample:{...tick,axis:"regular",tradeTs,tsSec:tradeTs,price,tradeVolume}});
 assert.deepEqual(update(null,first+310,105,2),{kind:"none"});
 const firstTrade = update(null,boundary+10,105,2);
 assert.equal(firstTrade.kind,"update");
 assert.equal(firstTrade.bar.time,boundary);
 assert.deepEqual([firstTrade.bar.open,firstTrade.bar.high,firstTrade.bar.low,firstTrade.bar.close,firstTrade.bar.volume],
   [105,105,105,105,2],"the displayed gap cannot seed actual OHLCV");
 assert.equal(firstTrade.bar.estimate,undefined);
 assert.equal(firstTrade.candle.estimate,undefined);
 const later = update(firstTrade.bar,boundary+20,107,3);
 assert.equal(later.kind,"update");
 assert.deepEqual([later.bar.open,later.bar.high,later.bar.low,later.bar.close,later.bar.volume],
   [105,107,105,107,5]);
 assert.equal(later.candle.estimate,undefined);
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

test("UC5 boundary receipt never seeds 1m socket OHLCV, including after correction", () => {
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
 const update = (deskChart:OverseasDeskChart, held:DeskCandle|null, offset:number, volume:number) => {
   const real = toDeskCandles([apiBar],null,deskChart,"",true);
   assert.deepEqual(real.map(row => [row.time,row.volume]),[[boundary-60,7]],
     "the current receipt is not an API-authority minute");
   const arrays = minuteDisplayArrays(real,deskChart.apiObservation,1);
   const timeframe = "1m";
   return deskLiveTickUpdate({rows:arrays.official,held,
     render:deskFormingRender({rows:arrays.display,indicators:arrays.indicators,forming:null,
       timeframe,theme:"light",market:"us"}),
     policy:"desk_all_sessions",candleAxis:null,deskChart,code:"AAPL",timeframe,
     sample:{...tick,axis:"regular",requestGeneration:deskChart.requestGeneration,
       tradeTs:boundary+offset,tsSec:boundary+offset,price:105+offset/10,tradeVolume:volume},
     theme:"light",market:"us"});
 };
 for (const state of ["final","forming"] as const) {
   const initial = makeChart(2,state);
   const first = update(initial,null,10,2);
   assert.equal(first.kind,"update");
   if (first.kind!=="update") continue;
   assert.equal(first.bar.volume,2);
   assert.equal(first.bar.open,106);
   const second = update(initial,first.bar,20,3);
   assert.equal(second.kind,"update");
   if (second.kind!=="update") continue;
   assert.equal(second.bar.volume,5,"socket volume accumulates once");
   const corrected = update(makeChart(3,state),second.bar,30,4);
   assert.equal(corrected.kind,"update");
   if (corrected.kind!=="update") continue;
   assert.equal(corrected.bar.volume,4,"a new generation drops the old socket tail");
 }
});

function nativeFixture(minutes: 120 | 240, date: string, offset: "-04:00" | "-05:00") {
  const at = (time: string) => Date.parse(`${date}T${time}:00${offset}`) / 1000;
  const start = at("04:00");
  const anchor = at(minutes === 120 ? "06:00" : "08:00");
  const regularStart = at("09:30");
  const regularEnd = at("16:00");
  const asOf = at("05:00");
  const hash = "a".repeat(64);
  const period = `${minutes}m`;
  const expected = { symbol: "AAPL", exchange: "NAS", period };
  const bars: OverseasLsChartBar[] = [{
    startTs: start, endTs: anchor, localDate: date.replaceAll("-", ""),
    localTime: "040000", localTimeEnd: minutes === 120 ? "060000" : "080000",
    tradingDate: date, serverSession: "premarket", open: 90, high: 120, low: 80,
    close: 100, volume: 999, amount: 0, origin: "ls_g3203", finality: "forming",
  }];
  const window = (session: string, sessionStartTs: number, endTs: number) => ({
    trading_date: date, session, session_start_ts: sessionStartTs, end_ts: endTs,
    calendar_generation: hash, slot_generation: hash,
  });
  const raw = {
    schema_version: 1, view: "desk_all_sessions_v1", state: "available",
    reason: "raw_source_observation", dispatch: "native",
    request: { ...expected, view: "desk_all_sessions_v1", session: "all",
      days: null, to: null, limit: 3000, include_today: true },
    request_generation: hash, content_generation: null, as_of: asOf,
    valid_until: null, retry_at: null, forming: null,
    generations: { calendar: hash, slot: hash, source: null, evidence: null, policy: null },
    range: { from_ts: start, to_ts: regularEnd, observed_to_ts: asOf, trading_dates: [date] },
    windows: [window("premarket", start, regularStart), window("regular", regularStart, regularEnd)],
    authority: {
      schema_version: 1, market: "us", exchange: "NAS", state: "open", reason: "session_open",
      active_session: "premarket", calendar_state: "confirmed_open", trading_date: date,
      basis: "confirmed", as_of: asOf, valid_until: asOf + 30, session_start_ts: start,
      calendar_generation: hash, slot_generation: hash, authority_generation: hash,
    },
    observed_rows: [{
      base_index: 0, row_content_generation: hash, ts: start, ts_end: anchor,
      market_session: "premarket", attribution: "confirmed", reason: "raw_source_observation",
      native_verified: false, price_basis: null,
    }],
    rows: [{
      ts: start, ts_end: anchor, trading_date: date, market_session: "premarket",
      attribution: "confirmed", kind: "native", state: "forming", reason: "raw_source_observation",
      price_basis: "raw", o: 90, h: 120, l: 80, c: 100, v: 999, origin: "ls_g3203",
      data_as_of: null, required_count: null, verified_trade_count: null,
      verified_no_trade_count: null, source_generation: null, evidence_generation: null,
    }],
    confirmed_session_counts: { premarket: 1 }, unconfirmed_count: 0,
    native_bucket_observation: {
      contract: "uc2_native_bucket_observation_v1", period_minutes: minutes,
      request_generation: 7, in_progress_bucket_start: start, socket_authority_from: anchor,
      last_api_bucket_start: start, completed_at: asOf, provider_as_of: null,
      provider_as_of_reason: "provider_asof_unknown",
    },
  };
  const decode = (wire: unknown = raw) => {
    const result = decodeDeskChart(JSON.parse(JSON.stringify(wire)), bars, expected);
    assert.ok(result.chart, result.reason);
    return result.chart;
  };
  const frame = (tradeTs: number, price = 105, tradeVolume = 2, accVolume = 1002): DeskLiveQuoteFrame => ({
    code: "AAPL", price, tradeVolume, accVolume, change: 0, changeRate: 0,
    open: null, high: null, low: null, strength: null, tradeTime: "", ts: tradeTs * 1000,
    tradeTs, tradingDate: date, axis: tradeTs < regularStart ? "premarket" : "regular", priceBasis: "raw",
  });
  const update = (chart: OverseasDeskChart, held: DeskCandle | null, sample: DeskLiveSample) => {
    const rows = toDeskCandles(bars, null, chart, "", true);
    return deskLiveTickUpdate({
      rows, held, render: deskFormingRender({ rows, forming: null, timeframe: period, theme: "light", market: "us" }),
      policy: "desk_all_sessions", candleAxis: null, deskChart: chart,
      code: expected.symbol, timeframe: period, sample, theme: "light", market: "us",
    });
  };
  const batch = (frames: DeskLiveQuoteFrame[], requestGeneration: string) =>
    chartTicksForBatch(frames, period, requestGeneration, true).map(tick => ({
      ...tick, tsSec: Math.floor(tick.ts / 1000),
    }));
  return { raw, decode, frame, update, batch, anchor, regularEnd };
}

for (const [date, offset, anchors] of [
  ["2026-08-07", "-04:00", ["10:00", "12:00"]],
  ["2026-11-12", "-05:00", ["11:00", "13:00"]],
] as const) {
  for (const minutes of [120, 240] as const) {
    test(`native wire ${minutes}m ${offset}: overlapping API tick adds zero, next ET bucket keeps individual trades`, () => {
      const { decode, frame, update, batch, anchor } = nativeFixture(minutes, date, offset);
      const chart = decode();
      const [overlap] = batch([frame(anchor - 1)], chart.requestGeneration);
      assert.deepEqual(update(chart, null, overlap), { kind: "none" }, "overlapping API bucket adds zero socket volume");

      const at = anchor + 300;
      const trades = batch([
        frame(at), frame(at, 108, 3, 1005), frame(at, 108, 3, 1008),
        // In EST this trade lies past a UTC floor boundary but still in the same ET bucket.
        frame(anchor + minutes * 60 - 60, 97, 1, 1009),
      ], chart.requestGeneration);
      let held: DeskCandle | null = null;
      const expected = [[105,105,105,105,2], [105,108,105,108,5], [105,108,105,108,8], [105,108,97,97,9]];
      const bucket = Date.parse(`${date}T${anchors[minutes === 120 ? 0 : 1]}:00Z`) / 1000;
      for (const [index, ohlcv] of expected.entries()) {
        const sample = trades[index];
        assert.ok(sample, "the original trade survived batch handling");
        const result = update(chart, held, sample);
        assert.equal(result.kind, "update", "the decoded observation authorizes the next bucket");
        held = result.bar;
        assert.equal(held.time, bucket);
        assert.deepEqual([held.open, held.high, held.low, held.close, held.volume], ohlcv);
        assert.equal(result.volume.value, held.volume);
        assert.equal(result.candle.time, bucket);
        assert.deepEqual(update(chart, held, { ...sample }), { kind: "none" }, "replayed last trade adds zero volume");
      }
    });
  }
}

test("native wire drops wrong sessions and old generations and starts fresh on API re-fetch", () => {
  const { raw, decode, frame, update, batch, anchor, regularEnd } = nativeFixture(120, "2026-11-12", "-05:00");
  const chart = decode();
  const next = anchor + 120 * 60;
  const [old] = batch([frame(next + 10)], chart.requestGeneration);
  const first = update(chart, null, old);
  assert.equal(first.kind, "update");
  assert.deepEqual(update(chart, first.bar, { ...old, tradeTs: next + 9 }), { kind: "none" });
  assert.deepEqual(update(chart, first.bar, { ...old, tradeTs: anchor + 5 }), { kind: "none" });

  const [outside] = batch([frame(regularEnd)], chart.requestGeneration);
  for (const [view, sample] of [
    [chart, outside],
    [chart, { ...old, axis: "regular" as const }],
    [chart, { ...old, code: "MSFT" }],
    [chart, { ...old, priceBasis: null }],
    [decode({ ...raw, authority: { ...raw.authority, state: "closed", active_session: null, session_start_ts: null } }), old],
    [decode({ ...raw, state: "stale" }), old],
  ] as const) {
    assert.deepEqual(update(view, null, sample), { kind: "none" });
  }
  const refreshed = decode({
    ...raw, state: "unavailable", rows: [], request_generation: "b".repeat(64), native_bucket_observation: {
      ...raw.native_bucket_observation, request_generation: 8,
      in_progress_bucket_start: anchor, socket_authority_from: next,
    },
  });
  assert.deepEqual(update(refreshed, first.bar, old), { kind: "none" });
  const [overlap, fresh] = batch([frame(next - 1), frame(next + 10, 108, 3)], refreshed.requestGeneration);
  assert.deepEqual(update(refreshed, first.bar, overlap), { kind: "none" });
  const result = update(refreshed, first.bar, fresh);
  assert.equal(result.kind, "update");
  assert.equal(result.bar.time, first.bar.time);
  assert.equal(result.bar.open, 108);
  assert.equal(result.bar.volume, 3, "a prior acquisition cannot seed this bucket");
  assert.equal(result.bar.socketGeneration, 8);
});

test("native observation decoder validates its contract and rejects a mismatched desk period", () => {
  const { raw, decode, anchor } = nativeFixture(120, "2026-11-12", "-05:00");
  const obs = raw.native_bucket_observation;
  for (const period_minutes of [3, 5, 10, 15, 30, 60, 120, 240]) {
    const observed = {...obs, period_minutes};
    assert.deepEqual(decodeNativeBucketObservation(observed), observed);
  }
  for (const invalid of [
    { contract: "uc2_api_observation_v1" }, { period_minutes: 1 }, { period_minutes: 0 },
    { period_minutes: 3.5 }, { period_minutes: Number.MAX_SAFE_INTEGER + 1 }, { request_generation: 0 },
    { in_progress_bucket_start: -1 }, { socket_authority_from: obs.in_progress_bucket_start },
    { last_api_bucket_start: anchor }, { completed_at: NaN }, { provider_as_of: anchor },
    { provider_as_of_reason: "other" },
  ]) assert.equal(decodeNativeBucketObservation({ ...obs, ...invalid }), null);
  assert.equal(decode({ ...raw, native_bucket_observation: { ...obs, period_minutes: 240 } }).nativeBucketObservation, null);
});
