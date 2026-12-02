import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import type { DeskCandle } from "../types";
import type { MinuteDisplayObservation } from "@/lib/api/chart-observation";
import { chartViewState, projectChartView, projectChartSeries, toDeskSeries, buildChartSeriesPatch, normalizeCandleAuthority, normalizeChartCandles, partialMinutePatch, projectChartIndicators, projectMinuteDisplay, selectIndicatorBars } from "./chart-projection";
import { planChartRequest } from "./chart-request";
import { DeskMinuteSource } from "./minute-source";
import { buildDeskIndicators, buildDeskIndicatorsWithGaps } from "./indicators";
import { krDeskLiveAdapter } from "./kr";
import { toDeskCandles, usDeskLiveAdapter } from "./us";
import { getDeskHistorySeries } from "@/lib/api/desk-history";

const row = (time: number, close = 100): DeskCandle => ({ time, open: close, high: close, low: close, close, volume: 2 });
const sessionRows = (session: string) => [0, 3, 10].map(i => ({ ...row(6000 + i * 60, 100 + i),
  displaySession: session, tradingDate: "2026-11-04", attribution: "confirmed" as const, evidenceState: "final" as const }));
const observation = (session: string, complete = true, first: number | null = 6000): MinuteDisplayObservation => ({
  api_authority_before: 6660, sessions: [{ session, trading_date: "2026-11-04", window_start: 5880,
    window_end: 6660, first_trade_ts: first, api_authority_before: 6660,
    complete, pagination_complete: complete, session_start_reached: complete, supply_policy_clear: true, parsing_ok: true }],
});

test("KR/US session inputs use one projection for sparse, mixed, incomplete and all-empty intervals", () => {
  for (const minutes of [1, 5]) {
    for (const complete of [true, false]) {
      const results = ["UN:regular", "regular"].map(session => projectMinuteDisplay({
        rows: sessionRows(session), observation: observation(session, complete), minutes,
      }));
      const values = (rows: DeskCandle[]) => rows.map(({displaySession, ...bar}) => { void displaySession; return bar; });
      assert.deepEqual(values(results[0].display), values(results[1].display));
      assert.deepEqual(results[0].indicators, results[1].indicators);
      assert.equal(results[0].display.some(r => r.time < 6000 || r.time >= 6660), false);
      assert.ok(results[0].official.every(r => !r.estimate));
      if (complete && minutes === 5) {
        assert.equal(results[0].display[0].estimate, "contains_estimated_minutes");
        assert.equal(results[0].display[1].estimate, "no_trade_display");
        assert.equal(results[0].display[0].volume, 4);
      }
    }
  }
  assert.deepEqual(projectMinuteDisplay({ rows: [], observation: observation("regular", true, null), minutes: 1 }).display, []);
});

test("native US 5m keeps the provider grid, V0 OHLC and MA5; only the observed interior gap gets a dash", () => {
  const base = 6060, span = 300;
  const rows = [0, 1, 2, 3, 4, 6, 8, 11, 13, 17, 19, 21, 23, 25, 27, 29, 31].map(i => ({
    ...row(base + i * span, 100 + i), attribution: "confirmed" as const, evidenceState: "final" as const,
  }));
  rows[4] = { ...rows[4], open: 102, high: 107, low: 99, volume: 0 };
  const window = (session: string, from: number, to: number) => ({
    ...observation(session).sessions[0], window_start: base + from * span, window_end: base + to * span,
    api_authority_before: base + to * span,
  });
  const view = projectMinuteDisplay({rows, minutes: 5, native: true, observation: {
    api_authority_before: base + 24 * span, sessions: [
      window("regular", 0, 7), window("daytime", 8, 12),
      {...window("premarket", 12, 16), session_start_reached: false},
      {...window("after", 17, 20), pagination_complete: false},
      {...window("after", 21, 24), supply_policy_clear: false},
      window("after", 25, 30),
    ],
  }});
  assert.deepEqual(view.official, rows);
  assert.deepEqual(view.display.filter(r => r.estimate), [{
    time: base + 5 * span, open: 104, high: 104, low: 104, close: 104, volume: 0,
    tradingDate: "2026-11-04", marketSession: undefined, displaySession: "regular",
    attribution: "confirmed", estimate: "no_trade_display",
  }]);
  assert.deepEqual(view.display.filter(r => r.estimate == null), rows);
  assert.deepEqual(view.indicators.ma5.slice(4, 7), [102, null, null]);
  assert.deepEqual(projectMinuteDisplay({rows, minutes:5, native:true}).display, rows);
});

test("native 5m partial rows paint at the requested interval while official inputs remain empty", () => {
  const display_rows = [6060, 6660].map(ts => ({ts,open:10,high:13,low:9,close:12,volume:7}));
  const acquisition = {
    contract:"minute_first_page_v1", acquisition_id:"native", revision:1, state:"partial",
    continuation:"next", request_generation:1, api_authority_before:6960, deadline_ms:20_000,
    provider_calls_total:1, complete:false, pagination_complete:false, display_rows,
  } as const;
  const patch = partialMinutePatch(acquisition, 5, null, () => "regular", true);
  assert.deepEqual(patch.overlay.candles, display_rows.map(({ts,...values}) => ({time:ts,...values})));
  assert.deepEqual(patch.overlay.candleAuthority?.timeSlots, [{time:6360}]);
  assert.deepEqual(patch.overlay.officialCandles, []);
  assert.deepEqual(patch.overlay.indicators?.ma5, [null, null]);
});

test("US main chart requests 5m and 3m separately, and shares an in-flight direct 3m with today", async t => {
  assert.equal(planChartRequest({market:"us", timeframe:"60m", limit:20_000}).limit, 359);
  const first = Date.parse("2026-11-06T14:30:00Z") / 1000, asOf = first + 1200 + 20;
  const hash = "a".repeat(64);
  const oldFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = oldFetch; });
  for (const timeframe of ["5m", "3m"]) {
    const symbol = timeframe === "5m" ? "W5SEPARATE" : "W5SHARED";
    const expected3m = [first, first + 180];
    const periods: string[] = [];
    let entered!: () => void, release!: () => void;
    const inFlight = new Promise<void>(resolve => { entered = resolve; });
    const gate = new Promise<void>(resolve => { release = resolve; });
    globalThis.fetch = async input => {
      const url = new URL(String(input), "http://fixture");
      if (!url.pathname.includes("/candles/")) return Response.json({data:{configured:true,entries:[]}});
      const period = url.searchParams.get("period")!;
      if (period === "D") return Response.json({symbol,period,candles:[],current_bar_state:"not_expected"});
      periods.push(period);
      if (period === timeframe) { entered(); await gate; }
      const candles = (period === "3m" ? expected3m : [first, first + 300]).map((ts, i) => ({
        ts, ts_end:ts + Number.parseInt(period) * 60, o:10+i, h:17+i, l:9+i, c:13+i, v:21+i,
        trading_date:"2026-11-06", finality:"final",
      }));
      return Response.json({symbol, period, candles, bar_labeling:"interval_start", current_bar_state:"not_expected",
        desk_chart:{schema_version:1,view:"desk_all_sessions_v1",state:"available",reason:"raw_source_observation",
          request:{symbol,exchange:"NAS",period,days:1,to:null,limit:Number(url.searchParams.get("limit")),include_today:true,session:"all",view:"desk_all_sessions_v1"},
          request_generation:hash,content_generation:null,as_of:asOf,valid_until:null,retry_at:null,dispatch:"own",range:null,windows:[],forming:null,
          authority:{schema_version:1,market:"us",exchange:"NAS",state:"unknown",reason:"calendar_unverified",as_of:asOf,valid_until:asOf+30,
            active_session:null,trading_date:null,session_start_ts:null,calendar_state:"unverified",basis:"unverified",slot_generation:hash,calendar_generation:null,authority_generation:null},
          generations:{calendar:null,slot:null,source:null,evidence:null,policy:"fixture"},rows:[],
          observed_rows:candles.map((bar, base_index) => ({base_index,row_content_generation:hash,ts:bar.ts,ts_end:bar.ts_end,
            market_session:"regular",attribution:"confirmed",reason:"raw_source_observation",native_verified:false,price_basis:"raw"})),
          confirmed_session_counts:{regular:candles.length},unconfirmed_count:0},
      });
    };
    const minuteSource = new DeskMinuteSource("us");
    const candleLimit = planChartRequest({market:"us", timeframe, limit:20_000}).limit;
    assert.equal(candleLimit, timeframe === "5m" ? 528 : 720);
    const ctx = {code:symbol,exchange:"NAS",session:"regular",timeframe,candleLimit,minuteSource};
    const stop = minuteSource.activate(ctx);
    const main = minuteSource.trackMain(ctx, () => usDeskLiveAdapter.fetchCandles(ctx));
    try {
      await Promise.race([inFlight, main.then(() => assert.fail("main did not request its native period"))]);
      const today = usDeskLiveAdapter.fetchIntraday!(ctx);
      release();
      const [chart, auxiliary] = await Promise.all([main, today]);
      assert.deepEqual(periods, timeframe === "5m" ? ["5m", "3m"] : ["3m"]);
      assert.deepEqual(chart.overlay.officialCandles?.map(r => [r.time, r.high, r.volume]), [
        [first, 17, 21], [first + Number.parseInt(timeframe) * 60, 18, 22],
      ]);
      assert.deepEqual(auxiliary.overlay.intraday?.points?.map(point => [point.plotTs, point.value, point.volume]),
        expected3m.map((ts, i) => [ts, 13+i, 21+i]));
    } finally { release(); stop(); }
  }
});

test("history extension keeps official mixed-bucket values and never uses estimates", () => {
  const official = Array.from({ length: 5 }, (_, i) => row(6000 + i * 300, 100 + i));
  const display = official.map((bar, i) => i === 4 ? { ...bar, close: 999, estimate: "contains_estimated_minutes" as const } : bar);
  display.push({ ...row(7500, 999), estimate: "no_trade_display" });
  const result = projectChartIndicators(official, display, 5);
  assert.equal(result.ma5[4], 102);
  assert.equal(result.ma5[5], null);
  assert.equal(selectIndicatorBars(display).length, 4);
  assert.equal(buildDeskIndicatorsWithGaps(display, 300).ma5[4], null);
});

test("gap resets minute windows; contiguous session/date transitions and daily windows keep existing meaning", () => {
  const rows = Array.from({length: 10}, (_, i) => row(6000 + i * 60, 100 + i));
  assert.equal(projectChartIndicators(rows, rows, 1).ma5[4], 102);
  const gap = rows.map((bar, i) => ({ ...bar, time: bar.time + (i >= 5 ? 60 : 0) }));
  assert.equal(projectChartIndicators(gap, gap, 1).ma5[5], null);
  assert.equal(projectChartIndicators(gap, gap, 1).ma5[9], 107);
  const sessions = rows.map((bar, i) => ({...bar, displaySession: i < 5 ? "regular" : "after", tradingDate: i < 5 ? "2026-11-04" : "2026-11-05"}));
  assert.deepEqual(projectChartIndicators(sessions, sessions, 1), buildDeskIndicators(rows));
  assert.deepEqual(projectChartIndicators(gap, gap), buildDeskIndicators(gap));
});

test("shared normalization preserves metadata, last duplicate and authority defaults", () => {
  const last = {...row(6000), origin: "provider", finality: "forming" as const};
  assert.deepEqual(normalizeChartCandles([row(6060), row(6000, 1), row(6120, 0), row(NaN), last]), [last, row(6060)]);
  const authority = normalizeCandleAuthority({ state: "not_expected", finality: "forming", source: "provider" });
  assert.equal(authority.source, "provider");
  assert.equal(authority.currentBarTs, null);
  const facts = {state:"not_expected" as const, finality:"provisional" as const};
  const emptyAuthority = {confirmed:false, fallback:{state:"missing_retryable" as const}};
  assert.equal(toDeskSeries([], facts, emptyAuthority).authority.state, "missing_retryable");
  assert.equal(toDeskSeries([], facts, {...emptyAuthority, confirmed:true}).authority.state, "not_expected");
  assert.equal(toDeskSeries([last], facts, emptyAuthority).authority.currentBarTs, null);

});

test("KR fallback without completion evidence breaks a real gap and preserves its notice", async () => {
  const previous = globalThis.fetch;
  const candles = [0,1,2,3,4,6].map(i => ({ ts: 6000 + i*60, o:100, h:101, l:99, c:100, v:2, finality:"final" }));
  globalThis.fetch = (async () => new Response(JSON.stringify({ source:"history-cache:KIS", period:"1m", candles,
    provider_error_class:"gap", empty_reason:"일부 데이터 없음", current_bar_state:"not_expected" }), { headers: {"content-type":"application/json"} })) as typeof fetch;
  try {
    const patch = await krDeskLiveAdapter.fetchCandles({ code:"005930", session:"UN", timeframe:"1m" });
    assert.equal(patch.overlay.indicators?.ma5[4], 100);
    assert.equal(patch.overlay.indicators?.ma5[5], null);
    assert.equal(patch.overlay.candles?.length, 6);
    assert.match(patch.partialNote ?? "", /일부 데이터 없음/);
  } finally { globalThis.fetch = previous; }
});


test("normalized patches keep scope, incomplete authority and explicit clearing separate from retained fields", () => {
  const candles = [row(6000)];
  const authority = normalizeCandleAuthority({ state: "missing_retryable" });
  const indicators = projectChartIndicators(candles, candles, 1);
  for (const axis of ["UN", null] as const) {
    const patch = buildChartSeriesPatch({ candles, authority }, {
      axis, liveBarPolicy: "off", indicators,
      overlay: { officialCandles: candles, sessionFormingBar: null },
      partialNote: "일부 데이터 없음", retainOverlay: false,
    });
    assert.equal(patch.overlay.candleAxis, axis);
    assert.equal(patch.overlay.candleAuthority, authority);
    assert.equal(patch.overlay.persistenceCoverage, null);
    assert.equal(patch.overlay.sessionFormingBar, null);
    assert.equal(patch.overlay.indicators, indicators);
    assert.equal(Object.hasOwn(patch.overlay, "rsSeries"), false);
    assert.equal(patch.retainOverlay, false);
  }
  const empty = buildChartSeriesPatch({ candles: [] }, { axis: null, liveBarPolicy: "off" });
  assert.deepEqual(empty.overlay.candles, []);
  assert.equal(Object.hasOwn(empty.overlay, "sessionFormingBar"), false);
  assert.equal(Object.hasOwn(empty, "retainOverlay"), false);
});

test("normalized chart transitions distinguish empty success, empty failure, partial rows and retained refresh", () => {
  assert.deepEqual(chartViewState({count:0, emptyNotes:["체결 없음"]}), {retainOverlay:false, partialNote:"체결 없음"});
  assert.throws(() => chartViewState({count:0, failure:"조회 실패"}), /조회 실패/);
  assert.throws(() => chartViewState({count:1, failure:"조회 실패"}), /조회 실패/);
  const retained = buildChartSeriesPatch({candles:[]}, {axis:"UN", liveBarPolicy:"off", retainOverlay:true, partialNote:"갱신 지연"});
  assert.deepEqual(retained, {overlay:{}, retainOverlay:true, partialNote:"갱신 지연"});
  // The same decoded rows and observation have the same projection on initial
  // and older-page loads. Before-first-trade intervals still cannot fill.
  const partial = projectChartSeries({ rows: [row(6000)], error: "조회 실패", emptyKind: "query_failed" });
  assert.equal(partial.display.length, 1);
  assert.equal(partial.display[0].close, 100);
  assert.equal(partial.partialNote, "차트 조회 실패");
  const recovered = projectChartSeries({ rows: [row(6000)], retain: true, hasDisplayedCandles: false });
  assert.equal(recovered.retainOverlay, false);
  assert.equal(recovered.display.length, 1);
  const input = {rows:sessionRows("UN"), observation:observation("UN"), minutes:1};
  assert.deepEqual(projectChartView(input), projectMinuteDisplay(input));
  assert.deepEqual(projectChartView({rows:[], observation:observation("regular", true, null), minutes:1}).display, []);
});


test("KR/US adapters and older history keep received rows on failure and accept empty success", async () => {
  const previous = globalThis.fetch;
  try {
    for (const market of ["kr", "us"] as const) {
      for (const scenario of ["rows", "empty", "failure"] as const) {
        const code = market === "kr" ? ({rows:"010130",empty:"010140",failure:"010150"})[scenario] : `R1${scenario.toUpperCase()}`;
        const candles = scenario === "empty" ? [] : [{ts: 1786060800, o:100, h:102, l:99, c:101, v:2, finality:"provisional", provisional:true}];
        globalThis.fetch = async input => {
          const url = String(input);
          if (!url.includes("candles")) return Response.json({status:"success", data:{entries:[]}});
          return Response.json({symbol:code, exchange:"NAS", period:"D", venue:"unified", candles,
            current_bar_state:"not_expected", current_bar_ts:null, live_leg_outcome:"no_row",
            error:scenario === "failure" ? "provider failure" : "", empty_kind:scenario === "empty" ? "axis_empty" : null});
        };
        const ctx = {code, exchange:"NAS", session:"UN", timeframe:"D"};
        const adapter = market === "kr" ? krDeskLiveAdapter : usDeskLiveAdapter;
        if (scenario === "failure") {
          const partial = await adapter.fetchCandles(ctx);
          assert.equal(partial.overlay.candles?.[0].close, 101);
          assert.match(partial.partialNote ?? "", /조회 실패/);
          assert.equal((await getDeskHistorySeries({...ctx, market, before:1786147200})).candles[0].close, 101);
          globalThis.fetch = async () => Response.json({symbol:code, exchange:"NAS", period:"D", venue:"unified", candles,
            current_bar_state:"not_expected", current_bar_ts:null, live_leg_outcome:"no_row"});
          const recovered = await adapter.fetchCandles(ctx);
          assert.equal(recovered.overlay.candles?.length, 1, "a failed response cannot poison the next read");
        } else {
          const patch = await adapter.fetchCandles(ctx);
          assert.equal(patch.overlay.candles?.length, candles.length, market);
          assert.equal(patch.overlay.candleAuthority?.currentBarTs, null, "historical provisional never becomes current");
          if (market === "kr" && scenario === "rows") assert.equal(patch.overlay.candles?.[0].provisional, true);
        }
      }
    }
  } finally {globalThis.fetch = previous;}
});

test("failed periodic checks retain only the existing overlay; unconfirmed empty cannot claim current authority", () => {
  const input = {rows:[row(6000)], error:"failed", retain:true, notes:["갱신 지연"], facts:{state:"present" as const, currentBarTs:6000}};
  const view = projectChartSeries(input);
  assert.equal(view.retainOverlay, true);
  assert.deepEqual(buildChartSeriesPatch({candles:view.display}, {axis:null, liveBarPolicy:"off", retainOverlay:view.retainOverlay, partialNote:view.partialNote}),
    {overlay:{}, retainOverlay:true, partialNote:"갱신 지연"});
  assert.equal(projectChartSeries({rows:[], facts:input.facts}).authority.state, "missing_retryable");
});

test('KIS/LS two-page adapters paint partial rows without inputs, then restore the exact full-path arrays and seeded RSI', async () => {
  const {createMinuteAcquisition}=await import('@/lib/api/minute-control');
  const {endWebSession,checkWebSession}=await import('@/lib/api/web-session');
  const {deskFormingRender}=await import('./forming-render');
  const oldFetch=globalThis.fetch;
  try { for (const market of ['kr','us'] as const) {
    const start=Date.parse(market==='kr'?'2026-11-06T01:00:00Z':'2026-11-06T15:00:00Z')/1000;
    const real=Array.from({length:40},(_,i)=>({...row(start+i*60,100+i%7),displaySession:'regular',tradingDate:'2026-11-06',attribution:'confirmed' as const,evidenceState:'final' as const}));
    // A gap followed by a long contiguous seed: RSI must recover identically.
    real.splice(5,1);
    const candles=real.map(r=>({ts:r.time,o:r.open,h:r.high,l:r.low,c:r.close,v:r.volume,finality:'final',trading_date:r.tradingDate}));
    const before=start+40*60;
    const obs={...observation('regular',market==='kr'),api_authority_before:before,sessions:[{...observation('regular',market==='kr').sessions[0],window_start:start,window_end:before,first_trade_ts:start,api_authority_before:before}]};
    const hash='a'.repeat(64);
    const completed={contract:'uc2_api_observation_v1',request_generation:7,api_authority_before:before,provider_as_of:null,provider_as_of_reason:'provider_asof_unknown',completed_at:before,
      sessions:obs.sessions.map(s=>({...s,reached_start:start,reached_end:before,reason:'api_observed',request_generation:7,provider_as_of:null,provider_as_of_reason:'provider_asof_unknown',completed_at:before,observed_one_minute_count:real.length,verified_no_trade_count:0}))};
    const desk={schema_version:1,view:'desk_all_sessions_v1',state:'available',reason:'raw_source_observation',request:{symbol:'W3TEST',exchange:'NAS',period:'1m',days:1,to:null,limit:40,include_today:true,session:'all',view:'desk_all_sessions_v1'},
      request_generation:hash,content_generation:null,as_of:before,valid_until:null,retry_at:null,dispatch:'own',range:null,windows:[],forming:null,
      authority:{schema_version:1,market:'us',exchange:'NAS',state:'unknown',reason:'calendar_unverified',as_of:before,valid_until:before+30,active_session:null,trading_date:null,session_start_ts:null,calendar_state:'unverified',basis:'unverified',slot_generation:hash,calendar_generation:null,authority_generation:null},
      generations:{calendar:null,slot:null,source:null,evidence:null,policy:'fixture'},rows:[],
      observed_rows:real.map((r,base_index)=>({base_index,row_content_generation:hash,ts:r.time,ts_end:r.time+60,market_session:'regular',attribution:'confirmed',reason:'raw_source_observation',native_verified:false,price_basis:'raw'})),
      confirmed_session_counts:{regular:real.length},unconfirmed_count:0,api_observation:completed};
    let full:Record<string,unknown>={symbol:'W3TEST',period:'1m',bar_labeling:'interval_start',candles,current_bar_state:'not_expected',live_leg_outcome:'no_row',
      minute_display:{...obs,minutes:real.map(r=>({candle:{ts:r.time,open:r.open,high:r.high,low:r.low,close:r.close,volume:r.volume},session:'regular',trading_date:r.tradingDate,finality:'final'}))},desk_chart:desk};
    let first:URL|undefined, firstSignal:AbortSignal|undefined, calls=0, release!:()=>void;
    const deferred=new Promise<void>(r=>{release=r;});
    globalThis.fetch=async(input,init)=>{
      const url=new URL(String(input),'http://fixture');
      if(url.pathname==='/auth/status')return Response.json({authenticated:true,configured:true,expires_at:new Date(Date.now()+60000).toISOString(),time_anchor:{anchor_id:'c'.repeat(32),server_ms:Date.now()}});
      if(!url.searchParams.has('acquisition'))return Response.json(full);
      calls++;
      const a={contract:'minute_first_page_v1',acquisition_id:market,revision:calls,state:calls===1?'partial':'finished',continuation:calls===1?'d'.repeat(64):null,
        request_generation:7,api_authority_before:before,deadline_ms:Number(url.searchParams.get('deadline_ms')),provider_calls_total:calls,
        display_rows:calls===1?real.slice(0,6).map(({time,...r})=>({ts:time,...r})):[],complete:false,pagination_complete:false};
      if(calls===1){first=url;firstSignal=init?.signal as AbortSignal;return Response.json({candles:[],chart_acquisition:a});}
      assert.equal(firstSignal?.aborted,false);assert.equal(init?.signal?.aborted,false);for(const [k,v]of first!.searchParams)assert.equal(url.searchParams.get(k),v);
      assert.equal(url.searchParams.get('continuation'),'d'.repeat(64));await deferred;
      return Response.json({...full,chart_acquisition:a});
    };
    endWebSession('logout');await checkWebSession();
    const adapter=market==='kr'?krDeskLiveAdapter:usDeskLiveAdapter;
    const parent=new AbortController();
    const ctx={code:market==='kr'?'005930':'W3TEST',exchange:'NAS',session:'UN',timeframe:'1m',candleLimit:40,minuteStartedAt:performance.now(),signal:parent.signal};
    const acquisition=createMinuteAcquisition(parent.signal,ctx.minuteStartedAt,7);
    const partial=await adapter.fetchCandles({...ctx,minuteAcquisition:acquisition});
    assert.equal(calls,1);assert.equal(partial.overlay.candles?.length,6);assert.deepEqual(partial.overlay.officialCandles,[]);
    assert.equal(projectChartIndicators(real.slice(0,6),real.slice(0,6),1).ma5[4],102,'fixture must produce MA5 without partial protection');
    assert.ok(Object.values(partial.overlay.indicators!).flat().every(v=>v===null));assert.equal(partial.overlay.liveBarPolicy,'off');
    const render=deskFormingRender({rows:partial.overlay.candles!,timeSlots:partial.overlay.candleAuthority?.timeSlots,forming:null,timeframe:'1m',theme:'light',market});
    assert.deepEqual(render.candles.find(r=>r.time===start+300),{time:start+300});assert.deepEqual(render.volumes.find(r=>r.time===start+300),{time:start+300});
    const next=adapter.fetchCandles({...ctx,minuteAcquisition:acquisition});await new Promise<void>(r=>setImmediate(r));assert.equal(calls,2);release();
    const finished=await next;acquisition.cancel();
    const legacy=await adapter.fetchCandles(ctx);
    for(const key of ['candles','officialCandles','indicators'] as const)assert.deepEqual(finished.overlay[key],legacy.overlay[key]);
    assert.ok(finished.overlay.indicators!.rsi14.at(-1)!=null, `${market}: final seeded RSI`);assert.equal(calls,2);
    // A finished floor is not a partial: its actual rows/MA stay eligible even with complete=false.
    const floorRows=Array.from({length:5},(_,i)=>({...real[i],time:6000+i*60,close:100+i}));
    const floor=projectChartView({rows:floorRows,minutes:1,observation:observation('regular',false)});
    assert.equal(floor.official.length,5);assert.equal(floor.display.length,5);assert.equal(floor.indicators.ma5.at(-1),102);
    full={...full,minute_display:{...full.minute_display as object,sessions:obs.sessions.map(s=>({...s,complete:false,pagination_complete:false}))},desk_chart:{...desk,api_observation:{...completed,sessions:completed.sessions.map(s=>({...s,complete:false,pagination_complete:false}))}}};
    assert.ok((await adapter.fetchCandles(ctx)).overlay.indicators!.rsi14.at(-1)!=null);
  }}finally{globalThis.fetch=oldFetch;}
});

const FIVE_BARS = [10, 20, 30, 40, 50];

/** Five 1m rows and the independent provider 3m response before a failed page. */
async function failedAfterFiveBars(market: 'kr' | 'us', timeframe: '1m' | '3m', gapNotice = false) {
  const {endWebSession,checkWebSession}=await import('@/lib/api/web-session');
  const aligned=Math.ceil(Date.parse(market==='kr'?'2026-11-06T00:00:00Z':'2026-11-06T14:30:00Z')/1000/180)*180;
  const bars=FIVE_BARS.map((p,i)=>({time:aligned+i*60,open:p,high:p,low:p,close:p,volume:i+1,
    displaySession:'regular',tradingDate:'2026-11-06',attribution:'confirmed' as const,evidenceState:'final' as const, finality:'final' as const}));
  const before=aligned+330; // the next page failed at 09:05:30
  const hash='a'.repeat(64);
  const win={session:'regular',trading_date:'2026-11-06',window_start:aligned,window_end:aligned+6*60,first_trade_ts:aligned,api_authority_before:before,
    complete:false,pagination_complete:false,session_start_reached:false,supply_policy_clear:true,parsing_ok:true};
  const wire=bars.map(r=>({ts:r.time,o:r.open,h:r.high,l:r.low,c:r.close,v:r.volume,finality:r.evidenceState,trading_date:r.tradingDate}));
  const completed={contract:'uc2_api_observation_v1',request_generation:7,api_authority_before:before,provider_as_of:null,provider_as_of_reason:'provider_asof_unknown',completed_at:before,
    sessions:[{...win,reached_start:aligned,reached_end:before,reason:'api_observed',request_generation:7,provider_as_of:null,provider_as_of_reason:'provider_asof_unknown',completed_at:before,observed_one_minute_count:5,verified_no_trade_count:0}]};
  const desk={schema_version:1,view:'desk_all_sessions_v1',state:'available',reason:'raw_source_observation',request:{symbol:'W3PART',exchange:'NAS',period:timeframe,days:1,to:null,limit:40,include_today:true,session:'all',view:'desk_all_sessions_v1'},
    request_generation:hash,content_generation:null,as_of:before,valid_until:null,retry_at:null,dispatch:'own',range:null,windows:[],forming:null,
    authority:{schema_version:1,market:'us',exchange:'NAS',state:'unknown',reason:'calendar_unverified',as_of:before,valid_until:before+30,active_session:null,trading_date:null,session_start_ts:null,calendar_state:'unverified',basis:'unverified',slot_generation:hash,calendar_generation:null,authority_generation:null},
    generations:{calendar:null,slot:null,source:null,evidence:null,policy:'fixture'},rows:[],
    observed_rows:bars.map((r,base_index)=>({base_index,row_content_generation:hash,ts:r.time,ts_end:r.time+60,market_session:'regular',attribution:'confirmed',reason:'raw_source_observation',native_verified:false,price_basis:'raw'})),
    confirmed_session_counts:{regular:5},unconfirmed_count:0,api_observation:completed};
  const server3=[[0,2],[3,4]].map(([a,b])=>({ts:aligned+a*60,o:bars[a].open,h:bars[b].high,l:bars[a].low,c:bars[b].close,
    v:bars.slice(a,b+1).reduce((t,r)=>t+r.volume,0),finality:b===4?'forming':'final',trading_date:'2026-11-06'}));
  const response={symbol:'W3PART',period:timeframe,bar_labeling:'interval_start',candles:timeframe==='1m'?wire:server3,current_bar_state:'not_expected',live_leg_outcome:'no_row',
    verified:false,
    minute_display:{api_authority_before:before,sessions:[win],minutes:bars.map(r=>({candle:{ts:r.time,open:r.open,high:r.high,low:r.low,close:r.close,volume:r.volume},session:'regular',trading_date:r.tradingDate,finality:r.evidenceState}))},
    desk_chart:timeframe==='1m'?desk:undefined,
    chart_acquisition:{contract:'minute_first_page_v1',state:'failed',acquisition_id:'w3',revision:2,continuation:null,request_generation:7,api_authority_before:before,deadline_ms:20000,provider_calls_total:2,complete:false,pagination_complete:false,display_rows:[]}};
  const oldFetch=globalThis.fetch;
  globalThis.fetch=async input=>{
    const url=new URL(String(input),'http://fixture');
    if(url.pathname==='/auth/status')return Response.json({authenticated:true,configured:true,expires_at:new Date(Date.now()+60000).toISOString(),time_anchor:{anchor_id:'c'.repeat(32),server_ms:Date.now()}});
    if(market==='us') assert.equal(url.searchParams.get('period'),timeframe,'US adapter requests the provider interval');
    return Response.json(gapNotice ? {...response,chart_acquisition:undefined,provider_error_class:'gap',provider_failure_reason:'일부 구간을 받지 못했습니다',empty_reason:''} : response);
  };
  try {
    endWebSession('logout');await checkWebSession();
    const adapter=market==='kr'?krDeskLiveAdapter:usDeskLiveAdapter;
    return {bars,patch:await adapter.fetchCandles({code:market==='kr'?'005930':'W3PART',exchange:'NAS',session:'UN',timeframe,candleLimit:40,minuteStartedAt:performance.now()})};
  } finally {globalThis.fetch=oldFetch;}
}

for (const market of ['kr','us'] as const) {
  test(`§2.4 acceptance: received bars, MA5 and open 3m bucket after a failed page (${market})`, async () => {
    const one=await failedAfterFiveBars(market,'1m');
    assert.equal(one.patch.overlay.officialCandles?.length,5,`${market}: official bars`);
    assert.deepEqual(one.patch.overlay.officialCandles?.map(r=>[r.open,r.high,r.low,r.close,r.volume]),FIVE_BARS.map((p,i)=>[p,p,p,p,i+1]));
    assert.equal(one.patch.overlay.indicators?.ma5.at(-1),30,`${market}: MA5 from the received bars`);
    assert.equal(one.patch.overlay.candleAuthority?.acquisition?.state,'failed');
    assert.equal(one.patch.overlay.candles?.length,5);
    const three=await failedAfterFiveBars(market,'3m');
    const shown=three.patch.overlay.candles!.map(r=>[r.open,r.high,r.low,r.close,r.volume]);
    assert.deepEqual(shown,[[10,30,10,30,6],[40,50,40,50,9]],`${market}: received 3m OHLCV`);
    assert.equal(three.patch.overlay.candles![0].finality,'final');
    assert.equal(three.patch.overlay.candles![1].finality,'forming');
    assert.equal(three.patch.overlay.candleAuthority?.acquisition?.state,'failed');
  });
}

test('a display estimate of 999 never enters official bars, MA5 or the 3m official aggregation', () => {
  const base=Math.ceil(Date.parse('2026-11-06T00:00:00Z')/1000/180)*180;
  const real=FIVE_BARS.map((p,i)=>({time:base+i*60,open:p,high:p,low:p,close:p,volume:i+1,displaySession:'regular',tradingDate:'2026-11-06',attribution:'confirmed' as const,evidenceState:'final' as const}));
  const estimate:DeskCandle={time:base+300,open:999,high:999,low:999,close:999,volume:0,estimate:'no_trade_display',displaySession:'regular',tradingDate:'2026-11-06',attribution:'confirmed'};
  for (const minutes of [1,3]) {
    const view=projectMinuteDisplay({rows:[...real,estimate],minutes});
    assert.ok(view.official.every(r=>r.estimate==null&&r.high<999),`${minutes}m official input excludes the estimate`);
    assert.equal(view.official.reduce((t,r)=>t+r.volume,0),15);
    if(minutes===1)assert.equal(view.indicators.ma5[4],30);
    assert.ok(view.display.some(r=>r.estimate),`${minutes}m: the estimate is still shown`);
  }
});

test('older history slots shift the user range without changing pan or zoom', async () => {
  const ts=await import('typescript');const {readFileSync}=await import('node:fs');
  const panel=readFileSync(new URL('../DeskChartPanel.tsx',import.meta.url),'utf8');
  const rangeStart=panel.indexOf('    if (firstMinuteWindow != null) {');
  const rangeBlock=ts.transpile(panel.slice(rangeStart,panel.indexOf('    // E2E reads',rangeStart)),{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.None});
  let moved:unknown;
  const preserve=new Function('firstMinuteWindow','visibleBarsRef','applyVisibleBars','drawnTotal','oldRange','added','previousTotal','candleAuthority','chartRef',rangeBlock);
  preserve(null,{},()=>assert.fail('must preserve the user range'),10,{from:1.25,to:3.75},2,6,
    {acquisition:{state:'finished'}},{current:{timeScale:()=>({setVisibleLogicalRange:(range:unknown)=>{moved=range;}})}});
  assert.deepEqual(moved,{from:3.25,to:5.75},'new older slots shift the range without changing pan/zoom');
});

test('US receipt no_trade state no longer drops a received provider row', () => {
  const bar = {startTs: 7200, open: 10, high: 10, low: 10, close: 10, volume: 0, finality: 'final' as const, captureCoverage: 'complete' as const, tradingDate: '2026-11-06', origin: 'ls'};
  const deskChart = {observedRows: [], apiObservation: null, rows: [{ts: 7200, state: 'no_trade', tradingDate: '2026-11-06', marketSession: 'regular',
    attribution: 'confirmed', reason: 'receipt', origin: null, open: null, high: null, low: null, close: null, volume: null}]};
  const rows = toDeskCandles([bar] as never, null, deskChart as never, 'x', true);
  assert.deepEqual(rows.map(r => [r.time, r.close, r.volume]), [[7200, 10, 0]]);
  assert.equal(rows[0].evidenceState, 'final', 'a receipt no_trade state does not exclude the row from indicator input');
});

test('older-history series keep a provider zero-volume row for the desk and the watch-bot chart alike', async () => {
  const previous = globalThis.fetch;
  const candles = [1786060800, 1786147200].map((ts, i) => ({ts, o: 100, h: 100, l: 100, c: 100, v: i === 0 ? 0 : 5, finality: 'final'}));
  const {endWebSession, checkWebSession} = await import('@/lib/api/web-session');
  globalThis.fetch = (async input => String(input).includes('/auth/status')
    ? Response.json({authenticated: true, configured: true, expires_at: new Date(Date.now() + 60000).toISOString()})
    : String(input).includes('candles')
    ? Response.json({symbol: '005930', period: 'D', venue: 'unified', candles, current_bar_state: 'not_expected', current_bar_ts: null, live_leg_outcome: 'no_row'})
    : Response.json({status: 'success', data: {entries: []}})) as typeof fetch;
  try {
    endWebSession('logout'); await checkWebSession();
    const history = await getDeskHistorySeries({code: '005930', market: 'kr', session: 'UN', timeframe: 'D', before: 1786233600});
    assert.deepEqual(history.candles.map(r => r.volume), [0, 5]);
    assert.deepEqual(history.officialCandles.map(r => r.volume), [0, 5]);
  } finally { globalThis.fetch = previous; }
});

test('a failed acquisition keeps the bars it already received; an empty failure is still an error', async () => {
  const {createMinuteAcquisition}=await import('@/lib/api/minute-control');
  const {endWebSession,checkWebSession}=await import('@/lib/api/web-session');
  const previous=globalThis.fetch;
  try {
    for (const rows of [[{ts:6000,o:1,h:1,l:1,c:1,v:1}], []]) {
      globalThis.fetch=async input=>new URL(String(input),'http://fixture').pathname==='/auth/status'
        ?Response.json({authenticated:true,configured:true,expires_at:new Date(Date.now()+60000).toISOString(),time_anchor:{anchor_id:'c'.repeat(32),server_ms:Date.now()}})
        :Response.json({});
      endWebSession('logout');await checkWebSession();
      const parent=new AbortController();
      const acquisition=createMinuteAcquisition(parent.signal,performance.now(),7);
      const failed={contract:'minute_first_page_v1',state:'failed',acquisition_id:'x',revision:1,continuation:null,request_generation:7,
        api_authority_before:6660,deadline_ms:20000,provider_calls_total:2,complete:false,pagination_complete:false,display_rows:[]};
      const read=acquisition.read('/api/markets/realtime/minute-candles/005930?period=1m',undefined,async()=>({candles:rows,chart_acquisition:failed}));
      if (rows.length) assert.equal(((await read) as {candles:unknown[]}).candles.length,1);
      else await assert.rejects(read,/조회 실패/);
      acquisition.cancel();
    }
  } finally {globalThis.fetch=previous;}
});

for (const market of ['kr','us'] as const) {
  test(`gap notice reaches the shared chart model with five received bars (${market})`, async () => {
    const {patch}=await failedAfterFiveBars(market,'1m',true);
    assert.equal(patch.overlay.officialCandles?.length,5);
    assert.equal(patch.overlay.candleAuthority?.acquisition,undefined);
    assert.match(patch.partialNote??'',/일부 구간을 받지 못했습니다/);
    assert.equal(patch.overlay.candleAuthority?.providerFailureReason,'일부 구간을 받지 못했습니다');
  });
}

import { candleAuthorityBadge } from "./chart-projection";

test("UNCOVER 현재 봉 없음 배지: 조회 실패 / 이번 칸만 없음 / 사실 부족을 서로 다른 문구로 보인다", () => {
  const base = { state: "missing_retryable" as const, expectedBucket: "1788000000", stateAsOf: "2026-11-12T01:03:00Z" };
  assert.equal(candleAuthorityBadge(normalizeCandleAuthority({ ...base, liveLegOutcome: "error", providerErrorClass: "query_failed" }))?.kind, "failed");
  assert.equal(candleAuthorityBadge(normalizeCandleAuthority({ ...base, liveLegOutcome: "bars" }))?.text, "이번 칸 봉 아직 없음 · 체결 수신 대기");
  assert.equal(candleAuthorityBadge(normalizeCandleAuthority({ ...base, liveLegOutcome: "no_row" }))?.text, "차트 데이터 다시 확인 중");
  assert.equal(candleAuthorityBadge(normalizeCandleAuthority({ state: "present", liveLegOutcome: "bars" })), null);
});

test("minute and period interruptions share Korean causes, received rows and a distinct cap notice", async () => {
  const {chartPartialNotice,chartTruncationNotice}=await import("@/lib/api/chart-series-state");
  for(const [reason,cause] of [
    ["provider_query_failed: g3204/W HTTP 500 IGW00201","공급자 요청 제한"],
    ["provider_query_failed: g3203/1m HTTP 503","공급자 조회 실패"],
    ["history_consumer_expired: g3204/W","응답 지연"],
    ["provider_response_invalid","시세 응답 오류"],
  ]) {
    const note=`일부만 받음 · ${cause} · 다시 조회`;
    assert.equal(chartPartialNotice(reason),note);
    for(const minutes of [undefined,1]) {
      const projected=projectChartSeries({rows:[row(6000)],minutes,incompleteReason:reason,facts:{state:"not_expected"}});
      assert.equal(projected.candles.length,1);
      assert.equal(projected.authority.providerFailureReason,note);
      assert.equal(projected.authority.providerErrorClass,"query_failed");
    }
  }
  assert.equal(chartTruncationNotice(true,"ls_page_cap"),"앞 구간 일부 · 조회 범위 상한");
  assert.equal(chartPartialNotice("ls_page_cap"),"");
  assert.equal(chartTruncationNotice(false,"provider_query_failed"),"");
});
