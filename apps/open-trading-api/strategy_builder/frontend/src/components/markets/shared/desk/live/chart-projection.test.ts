import assert from "node:assert/strict";
import test from "node:test";
import type { DeskCandle } from "../types";
import type { MinuteDisplayObservation } from "@/lib/api/chart-observation";
import { chartViewState, projectChartView, projectChartSeries, toDeskSeries, buildChartSeriesPatch, normalizeCandleAuthority, normalizeChartCandles, projectChartIndicators, projectMinuteDisplay, selectIndicatorBars } from "./chart-projection";
import { buildDeskIndicators, buildDeskIndicatorsWithGaps } from "./indicators";
import { krDeskLiveAdapter } from "./kr";
import { usDeskLiveAdapter } from "./us";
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
  const authority = normalizeCandleAuthority({ state: "not_expected", finality: "forming", source: "provider", displayComplete: false });
  assert.equal(authority.displayComplete, false);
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
  const authority = normalizeCandleAuthority({ state: "missing_retryable", displayComplete: false });
  const indicators = projectChartIndicators(candles, candles, 1);
  for (const axis of ["UN", null] as const) {
    const patch = buildChartSeriesPatch({ candles, authority }, {
      axis, liveBarPolicy: "off", indicators,
      overlay: { officialCandles: candles, sessionFormingBar: null },
      partialNote: "일부 데이터 없음", retainOverlay: false,
    });
    assert.equal(patch.overlay.candleAxis, axis);
    assert.equal(patch.overlay.candleAuthority, authority);
    assert.equal(patch.overlay.candleAuthority?.displayComplete, false);
    assert.equal(patch.overlay.candleEvidence, null);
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
  const input = {rows:sessionRows("UN"), observation:observation("UN"), minutes:1};
  assert.deepEqual(projectChartView(input), projectMinuteDisplay(input));
  assert.deepEqual(projectChartView({rows:[], observation:observation("regular", true, null), minutes:1}).display, []);
});


test("KR/US adapters and older history reject the same nonempty failure and accept empty success", async () => {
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
          await assert.rejects(adapter.fetchCandles(ctx), /차트 조회 실패/);
          await assert.rejects(getDeskHistorySeries({...ctx, market, before:1786147200}), /과거 시세 조회 실패/);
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
  const {endWebSession}=await import('@/lib/api/web-session');
  const {deskFormingRender}=await import('./forming-render');
  const oldFetch=globalThis.fetch;
  try { for (const market of ['kr','us'] as const) {
    endWebSession('logout');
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

test('partial projection suppresses 3m synthesis and panel history cannot re-enable indicators; finished restores mixed display', async () => {
  const {partialMinutePatch}=await import('./chart-projection');
  const {readFileSync}=await import('node:fs');const ts=await import('typescript');
  const {minuteEstimateTooltip}=await import('./minute-display-candles');
  const acquisition={contract:'minute_first_page_v1' as const,state:'partial' as const,acquisition_id:'fixture',revision:1,continuation:'c'.repeat(64),request_generation:1,
    deadline_ms:20000,api_authority_before:6660,provider_calls_total:1,complete:false,pagination_complete:false,
    display_rows:sessionRows('regular').map(({time,...r})=>({ts:time,...r}))};
  const partial=partialMinutePatch(acquisition,3,null,()=>null);
  assert.deepEqual(partial.overlay.candles,[]);assert.deepEqual(partial.overlay.officialCandles,[]);
  const finished=projectChartView({rows:sessionRows('regular'),observation:observation('regular'),minutes:3});
  assert.equal(finished.display[0].estimate,'contains_estimated_minutes');assert.match(minuteEstimateTooltip(finished.display[0])!,/표시용 분봉 포함/);
  const panel=readFileSync(new URL('../DeskChartPanel.tsx',import.meta.url),'utf8');
  const block=panel.slice(panel.indexOf('  const indicatorsReady ='),panel.indexOf('  useEffect(() => {\n    requestOlderRef'));
  const js=ts.transpile(block,{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.None});
  const rows=Array.from({length:25},(_,i)=>row(6000+i*60,100+i));
  const history=rows, current=rows.slice(20);
  const calculate=new Function('candleAuthority','useMemo','normalizeCandleSeries','selectIndicatorBars','historyOfficialRows','officialCandles','rows','hasKrDailyView','historyRows','projectChartIndicators','deskIntervalMinutes','timeframe','indicators','NO_INDICATORS',js+';return ind;');
  const {normalizeCandleSeries}=await import('./candles');
  for(const state of ['partial','failed','finished']) {
    const actual=calculate({acquisition:{state}},(f:()=>unknown)=>f(),normalizeCandleSeries,selectIndicatorBars,history,[],current,false,history,projectChartIndicators,()=>1,'1m',undefined,{});
    if(state==='finished')assert.equal(actual.ma5.at(-1),122,'overlapping official history must produce MA5 once finished');
    else assert.ok(Object.values(actual).flat().every(v=>v===null),'history must not bypass partial/failed guard');
  }
  assert.match(panel,/estimate === "no_trade_display" \? "-"/);
  const rangeStart=panel.indexOf('    if (firstMinuteWindow != null) {');
  const rangeBlock=ts.transpile(panel.slice(rangeStart,panel.indexOf('    // E2E reads',rangeStart)),{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.None});
  let moved:unknown;
  const preserve=new Function('firstMinuteWindow','visibleBarsRef','applyVisibleBars','formingRender','oldRange','added','previousTotal','candleAuthority','chartRef',rangeBlock);
  preserve(null,{},()=>assert.fail('must preserve the user range'),{total:10},{from:1.25,to:3.75},2,6,
    {acquisition:{state:'finished'}},{current:{timeScale:()=>({setVisibleLogicalRange:(range:unknown)=>{moved=range;}})}});
  assert.deepEqual(moved,{from:3.25,to:5.75},'new older slots shift the range without changing pan/zoom');
});
