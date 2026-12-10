import "@/test-support/network-isolation";
import { domainScopeSession, KR_RULES, US_RULES } from "./market-rules";
import assert from 'node:assert/strict';
import test from 'node:test';
import { readFileSync } from 'node:fs';
import ts from 'typescript';
import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { acceptDeskEntryDisplay, deskEntryReady, newDeskEntry, settleDeskEntry } from './entry-load';
import { DeskPeerPanel } from '../DeskPanels';
import { DeskFlowPanel } from '../DeskFlowPanel';
import { KR_PRESENTATION } from '../presentation';
import { krDeskLiveAdapter } from './kr';
import { TodayResponseFence } from './today-intraday';
import { responseStillCurrent } from './chart-check';
import { normalizeCandleAuthority } from './chart-projection';
import { DESK_HTTP_TIMEOUT_MS, deskDomainTimeoutMs, withDeskRequestTimeout } from './request-timeout';
import { errorMessage, type DeskDomainPatch, type DeskLiveContext, type DeskLiveOverlay } from './types';
const source = readFileSync(new URL('./useDeskLiveData.ts', import.meta.url), 'utf8');
const flush = () => new Promise<void>(resolve => setImmediate(resolve));

for (const market of ['kr', 'us']) test(`${market} entry waits for same-generation display; empty/failure terminates independently`, () => {
  let entry = newDeskEntry('kr:005930:J:D', 1, '005930', 'J', 'D');
  entry = settleDeskEntry(entry, 'candles', { overlay: { candles: [{ time: 1, open: 1, high: 1, low: 1, close: 1, volume: 1 }] } }, 100);
  entry = settleDeskEntry(entry, 'quote', { overlay: { watchlist: [{ code: '005930', name: '', price: 10, rate: 0 }] } });
  assert.equal(deskEntryReady(entry), false, 'HTTP completion is not display adoption');
  assert.equal(acceptDeskEntryDisplay(entry, 'old generation', 'chart', { code: '005930', session: 'J', timeframe: 'D', at: 101, count: 1 }), entry);
  assert.equal(acceptDeskEntryDisplay(entry, entry.key, 'quote', { code: '005930', axis: 'NX', value: 10 }), entry);
  entry = acceptDeskEntryDisplay(entry, entry.key, 'chart', { code: '005930', session: 'J', timeframe: 'D', at: 101, count: 1 });
  assert.equal(deskEntryReady(entry), false);
  entry = acceptDeskEntryDisplay(entry, entry.key, 'quote', { code: '005930', axis: 'J', value: 10 });
  assert.equal(deskEntryReady(entry), true);
  const next = newDeskEntry('kr:000660:NX:3m', 2, '000660', 'NX', '3m');
  assert.equal(deskEntryReady(next), false);
  assert.equal(deskEntryReady(settleDeskEntry(settleDeskEntry(next, 'candles', { overlay: { candles: [] } }), 'quote')), true);
  assert.match(source, /if \(!equityReady\) return;\s*return runDomain\("candles", adapter.fetchCandles\)/);
  assert.match(source, /if \(!intradayReady\) return;\s*return runDomain\("intraday", adapter.fetchIntraday\)/);
  // Execute the actual prerequisite timer: an unadopted success cannot wait forever.
  const timerStart = source.indexOf('  useEffect(() => {', source.indexOf('// Bound the initial prerequisites'));
  const timerEnd = source.indexOf('  // 계좌·주문은', timerStart);
  const timerJs = ts.transpile(source.slice(timerStart, timerEnd), { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.None });
  let state = next; let expire!: () => void; let errorState: unknown;
  const timer = new Function('useEffect', 'market', 'equityReady', 'entryVisible', 'entry', 'entryRef', 'deskEntryReady', 'window', 'setEntry', 'setStatus', 'DESK_HTTP_TIMEOUT_MS', timerJs);
  timer((fn: () => void) => fn(), market, true, true, state, { get current() { return state; } }, deskEntryReady,
    { setTimeout: (fn: () => void, ms: number) => { assert.equal(ms, 20000); expire = fn; return 1; }, clearTimeout: () => {} },
    (fn: (prev: typeof state) => typeof state) => { state = fn(state); }, (fn: (prev: object) => object) => { errorState = fn({}); }, 20000);
  expire(); assert.equal(deskEntryReady(state), true); assert.match(JSON.stringify(errorState), /조회 실패/);
  timer((fn: () => void) => fn(), market, true, false, state, { current: state }, deskEntryReady,
    { setTimeout: () => { throw new Error('inactive mobile home must not arm a display deadline'); } }, () => {}, () => {}, 20000);


});

test('actual flow runner aborts and fences stale REST/SSE after closing or changing context', async t => {
  const start = source.indexOf('  const runDomain = useCallback(');
  const js = ts.transpile(source.slice(start, source.indexOf('\n  // 정식 경로', start)), { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.None });
  let scope = { identity: '005930', session: 'J', chartIdentity: 'D', executionIdentity: '', flowActive: true };
  let applied = 0; let signal: AbortSignal | undefined; let resolve!: (patch: unknown) => void;
  const browser = { setInterval: () => 1, clearInterval: () => {}, addEventListener: () => {}, removeEventListener: () => {} };
  const doc = { visibilityState: 'visible', addEventListener: () => {}, removeEventListener: () => {} };
  const create = new Function('domainScopeSession', 'useCallback', 'adapter', 'apply', 'fail', 'makeCtx', 'TodayResponseFence', 'responseStillCurrent', 'performance', 'window', 'document', 'HIDDEN_VISIBILITY_STATE', 'requestScope', 'deskDomainTimeoutMs', 'withDeskRequestTimeout', js + ';return runDomain;');
  const runner = create(domainScopeSession, (f: unknown) => f, { market: 'kr', rules: KR_RULES, intervals: {} }, () => applied++, () => {}, () => ({ code: scope.identity, session: scope.session }), TodayResponseFence, responseStillCurrent, performance, browser, doc, 'hidden', { get current() { return scope; } }, deskDomainTimeoutMs, withDeskRequestTimeout);
  const cleanup = runner('flow', (ctx: { signal: AbortSignal }) => { signal = ctx.signal; return new Promise(r => { resolve = r; }); });
  t.after(cleanup); // also on a failed assertion: the open request keeps its 20s deadline timer otherwise
  scope = { ...scope, flowActive: false }; cleanup(); assert.equal(signal?.aborted, true);
  resolve({ overlay: {} }); await flush(); assert.equal(applied, 0);
  scope = { ...scope, flowActive: true }; const cleanup2 = runner('flow', () => new Promise(r => { resolve = r; })); t.after(cleanup2);
  scope = { ...scope, identity: '000660', session: 'NX' }; resolve({ overlay: {} }); await flush(); assert.equal(applied, 0); cleanup2();
  const flowStart = source.lastIndexOf('  useEffect(() => {', source.indexOf('    if (!flowReady) return;'));
  const flowEnd = source.indexOf('\n  useEffect(() => {\n    if (!equityReady) return;\n    return runDomain("news"', flowStart);
  const flowJs = ts.transpile(source.slice(flowStart, flowEnd), { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.None });
  const effects = new Function('useEffect', 'flowReady', 'market', 'setStatus', 'runDomain', 'adapter', 'streamReady', 'session', 'makeCtx', 'requestScope', 'setOverlay', flowJs);
  let starts = 0; let streams = 0; let late!: (patch: unknown, at: string) => void; const closes: (() => void)[] = [];
  const adapter = { fetchFlow: () => {}, openFlowStream: (_ctx: unknown, callback: typeof late) => { streams++; late = callback; return () => {}; } };
  const invoke = (active: boolean) => effects((fn: () => (() => void) | void) => { const close = fn(); if (close) closes.push(close); }, active, 'kr', () => {}, () => { starts++; return () => {}; }, adapter, true, 'NX', () => ({}), { get current() { return scope; } }, () => applied++);
  t.after(() => closes.forEach(close => close()));
  invoke(false); assert.equal(starts + streams, 0);
  invoke(true); assert.equal(starts, 1); assert.equal(streams, 1);
  closes.forEach(close => close()); late({}, 'later'); assert.equal(applied, 0);
  const mobile = readFileSync(new URL('../mobile/DeskMobileShell.tsx', import.meta.url), 'utf8');
  const mobileStart = mobile.indexOf('  useEffect(() => {');
  const mobileJs = ts.transpile(mobile.slice(mobileStart, mobile.indexOf('\n\n  const openSymbol', mobileStart)), { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.None });
  const mobileEffect = new Function('useEffect', 'controller', 'symbolScreen', 'activeTab', mobileJs);
  let visible = false; let tab = ''; let closeMobile!: () => void;
  const mobileController = { setEntryVisible: (value: boolean) => { visible = value; }, setTab: (value: string) => { tab = value; } };
  mobileEffect((fn: () => () => void) => { closeMobile = fn(); }, mobileController, { open: true }, 'flow');
  assert.equal(visible, true); assert.equal(tab, 'flow'); closeMobile(); assert.equal(visible, false); assert.equal(tab, 'chart');

});

test('flow cancellation reaches HTTP and prevents follow-up requests', async () => {
  const original = globalThis.fetch; const controller = new AbortController(); let requests = 0; let observed: AbortSignal | null | undefined;
  globalThis.fetch = async (_input, init) => {
    requests++; observed = init?.signal;
    return await new Promise<Response>((_resolve, reject) => init?.signal?.addEventListener('abort', () => reject(Object.assign(new Error('cancelled'), { name: 'AbortError' })), { once: true }));
  };
  try {
    const request = krDeskLiveAdapter.fetchFlow!({ code: '009150', session: 'J', timeframe: 'D', signal: controller.signal });
    await flush(); controller.abort(); await assert.rejects(request);
    assert.equal(observed?.aborted, true); assert.equal(requests, 1);
  } finally { controller.abort(); globalThis.fetch = original; }
});

test('peer and flow consumers distinguish unrequested, loading, empty and failed', () => {
  const peer = (phase: 'idle' | 'pending' | 'live' | 'failed') => renderToStaticMarkup(createElement(DeskPeerPanel, { presentation: KR_PRESENTATION, rows: [], status: { phase, reason: phase === 'pending' ? '조회 중' : undefined } }));
  assert.match(peer('idle'), /미조회/); assert.doesNotMatch(peer('idle'), /조회 실패/);
  assert.match(peer('pending'), /조회 중/); assert.match(peer('live'), /자료 없음/); assert.match(peer('failed'), /조회 실패/);
  const flow = renderToStaticMarkup(createElement(DeskFlowPanel, { data: {}, presentation: KR_PRESENTATION, theme: 'light', status: { phase: 'empty' }, resizable: false }));
  assert.match(flow, /자료 없음/);
});

test('common candle runner applies before continuation, including empty/3m partials; late finished drops and failure keeps partial', async () => {
  const {HistoryBackfillPending}=await import('./history-backfill');
  const start=source.indexOf('  const runDomain = useCallback(');
  const js=ts.transpile(source.slice(start,source.indexOf('\n  // 정식 경로',start)),{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.None});
  for(const scenario of ['late','empty','3m','failed','paint-timeout']) {
    let scope={identity:'005930',session:'UN',chartIdentity:'1m',executionIdentity:'',flowActive:true};
    const patches: unknown[]=[];let calls=0,failed=0,cancelled=0,resolve!:(p:unknown)=>void,reject!:(e:Error)=>void;
    let first: {signal?:AbortSignal;minuteAcquisition?:unknown;minuteStartedAt?:number}|undefined;
    let interval!:()=>void;
    const browser={setInterval:(f:()=>void)=>{interval=f;return 1;},clearInterval:()=>{},addEventListener:()=>{},removeEventListener:()=>{},
      setTimeout:()=>1,clearTimeout:()=>{},
      requestAnimationFrame:(f:()=>void)=>{assert.equal(patches.length,scenario==='late'||scenario==='failed'?1:0,'only received bars apply before paint');return scenario==='paint-timeout'?1:setImmediate(f);}};
    const doc={visibilityState:'visible',addEventListener:()=>{},removeEventListener:()=>{}};
    let overlay: DeskLiveOverlay = {};
    const setOverlay = (update: (prev: DeskLiveOverlay) => DeskLiveOverlay) => { overlay = update(overlay); };
    const failStart=source.indexOf('  const fail = useCallback(');
    const failJs=ts.transpile(source.slice(failStart,source.indexOf('  /** 체결통보 WS 연결 상태',failStart)),{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.None});
    const actualFail=new Function('useCallback','setEntry','settleDeskEntry','setOverlay','setStatus','errorMessage','rules','adapter',failJs+';return fail;')(
      (f:unknown)=>f,()=>{},settleDeskEntry,setOverlay,()=>{},errorMessage,KR_RULES,{market:'kr'});
    const deps={domainScopeSession,useCallback:(f:unknown)=>f,adapter:{market:'kr',rules:KR_RULES,intervals:{candles:60000}},
      apply:(_d:unknown,p:{overlay:DeskLiveOverlay})=>{patches.push(p);overlay={...overlay,...p.overlay};},fail:(domain:unknown,error:unknown)=>{failed++;actualFail(domain,error);},makeCtx:()=>({code:scope.identity,session:scope.session,timeframe:scenario==='3m'?'3m':'1m'}),
      TodayResponseFence,responseStillCurrent,errorMessage,performance,window:browser,document:doc,HIDDEN_VISIBILITY_STATE:'hidden',requestScope:{get current(){return scope;}},
      DESK_HTTP_TIMEOUT_MS,deskDomainTimeoutMs,withDeskRequestTimeout: (signal:AbortSignal, request:(s:AbortSignal)=>Promise<unknown>, timeout:number) => {
        assert.ok(timeout<=DESK_HTTP_TIMEOUT_MS,'each page including paint has a bounded budget');
        return withDeskRequestTimeout(signal, request, scenario==='paint-timeout'?10:timeout);
      },consumedMinuteIntent:{current:undefined},createMinuteAcquisition:()=>({cancel:()=>{cancelled++;}}),
      HistoryBackfillPending,setOverlay,hasDisplayedCandlesRef:{current:false}};
    const runner=new Function(...Object.keys(deps),js+';return runDomain;')(...Object.values(deps));
    const partial={overlay:{candles:scenario==='late'||scenario==='failed'?[{time:6000,open:1,high:1,low:1,close:1,volume:1}]:[],officialCandles:[],candleAuthority:{acquisition:{state:'partial'}}}};
    const cleanup=runner('candles',async(ctx:typeof first)=>{
      calls++;
      if(calls===1){first=ctx;return partial;}
      assert.equal(ctx?.minuteAcquisition,first?.minuteAcquisition);assert.notEqual(ctx?.signal,first?.signal);assert.equal(ctx?.minuteStartedAt,first?.minuteStartedAt);
      return new Promise((r,j)=>{resolve=r;reject=j;});
    });
    for(let i=0;i<4;i++)await flush();
    if(scenario==='paint-timeout') {
      await new Promise(r=>setTimeout(r,25));
      assert.equal(failed,1);assert.equal(calls,1);assert.equal(patches.length,0);
      interval();await flush();assert.equal(calls,1);cleanup();assert.ok(cancelled>=1);continue;
    }
    assert.equal(calls,2);assert.equal(patches.length,scenario==='late'||scenario==='failed'?1:0);interval();await flush();assert.equal(calls,2,'in-flight poll cannot overlap continuation');
    if(scenario==='late'){scope={...scope,identity:'000660'};cleanup();resolve({overlay:{candles:[]}});}
    else if(scenario==='failed')reject(Error('조회 실패'));
    else resolve({overlay:{candles:[]}});
    for(let i=0;i<3;i++)await flush();
    assert.equal(patches.length,1);
    if(scenario==='failed'){
      assert.equal(failed,1);assert.deepEqual(overlay.candles,partial.overlay.candles);assert.equal(overlay.candleAuthority?.acquisition?.state,'failed','actual fail preserves partial rows and failed display');
      interval();await flush();assert.equal(calls,2,'ordinary polling waits for the scheduled retry');
    }
    if(scenario!=='late')cleanup();assert.ok(cancelled>=1);
  }
});

test('eight minute pages paint successively; a third-page failure or scope change retains earlier bars', async t => {
  const { HistoryBackfillPending } = await import('./history-backfill');
  const start = source.indexOf('  const runDomain = useCallback(');
  const js = ts.transpile(source.slice(start, source.indexOf('\n  // 정식 경로', start)), {target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.None});
  t.mock.timers.enable({apis:['setTimeout']});
  const bars = Array.from({length:4_000}, (_, i) => ({time:6_000 + i * 60,open:1,high:1,low:1,close:1,volume:1}));
  for (const scenario of ['finished','failed','late']) {
    let scope = {identity:'005930',session:'UN',chartIdentity:'1m',executionIdentity:'',minuteIntentAt:100};
    let elapsed = 600, calls = 0, frames = 0, cancels = 0;
    let stopped = false;
    let overlay: DeskLiveOverlay = {};
    let failure: unknown;
    const budgets: number[] = [];
    const painted: number[] = [];
    const signals = new Set<AbortSignal>();
    const authoritative = normalizeCandleAuthority({});
    const deps = {
      domainScopeSession, useCallback:(f:unknown)=>f, adapter:{market:'kr',rules:KR_RULES,intervals:{}},
      apply: (_domain:unknown, patch:DeskDomainPatch) => {
        if (patch.retainOverlay) return;
        overlay = {...overlay,...patch.overlay};
        painted.push(overlay.candles?.length ?? 0);
      },
      fail: (_domain:unknown, error:unknown) => { failure = error; },
      makeCtx:()=>({code:scope.identity,session:scope.session,timeframe:scope.chartIdentity}),
      TodayResponseFence, responseStillCurrent, errorMessage, performance:{now:()=>elapsed},
      window:{setTimeout:()=>1,clearTimeout:()=>{},addEventListener:()=>{},removeEventListener:()=>{},
        requestAnimationFrame:(f:()=>void)=>{frames++;return setImmediate(f);}},
      document:{visibilityState:'visible',addEventListener:()=>{},removeEventListener:()=>{}},
      HIDDEN_VISIBILITY_STATE:'hidden', requestScope:{get current(){return scope;}}, hasDisplayedCandlesRef:{current:false},
      DESK_HTTP_TIMEOUT_MS, deskDomainTimeoutMs, consumedMinuteIntent:{current:undefined},
      withDeskRequestTimeout:(signal:AbortSignal, read:(s:AbortSignal)=>Promise<DeskDomainPatch>, budget:number) => {
        budgets.push(budget);
        return withDeskRequestTimeout(signal, read, budget);
      },
      createMinuteAcquisition:(signal:AbortSignal) => {
        const cancel = () => { if (!stopped) { stopped = true; cancels++; } };
        signal.addEventListener('abort', cancel, {once:true});
        return {cancel};
      },
      setOverlay:(update:(prev:DeskLiveOverlay)=>DeskLiveOverlay)=>{overlay=update(overlay);}, HistoryBackfillPending,
    };
    const runner = new Function(...Object.keys(deps),js+';return runDomain;')(...Object.values(deps));
    const cleanup = runner('candles', (ctx:DeskLiveContext) => {
      const revision = ++calls;
      assert.ok(ctx.signal);
      signals.add(ctx.signal);
      const state = revision === 8 || (scenario === 'late' && revision === 3) ? 'finished' :
        scenario === 'failed' && revision === 3 ? 'failed' : 'partial';
      const patch: DeskDomainPatch = {overlay:{
        candles:state==='failed'?[]:bars.slice(0,revision*500),
        candleAuthority:{...authoritative,acquisition:{contract:'minute_first_page_v1',state,revision,
          acquisition_id:'paged',continuation:state==='partial'?String(revision).padStart(64,'a'):null,
          request_generation:1,api_authority_before:250_000,deadline_ms:elapsed+20_000,provider_calls_total:revision,
          display_rows:[],complete:false,pagination_complete:false}},
      },partialNote:state==='failed'?'공급자 조회 실패':undefined};
      return new Promise(resolve=>setTimeout(()=>resolve(patch),3_200));
    });
    const limit = scenario === 'finished' ? 8 : 3;
    for (let revision=1; revision<=limit; revision++) {
      assert.equal(calls,revision,'every page must start before advancing the test clock');
      if (scenario==='late' && revision===3) {
        scope={...scope,identity:'000660'};
        cleanup();
        assert.equal(cancels,1,'effect cleanup cancels while page three is pending');
      }
      elapsed+=3_200;
      t.mock.timers.tick(3_200);
      for(let i=0;i<4;i++) await flush();
      assert.equal(overlay.candles?.length,scenario!=='finished'&&revision===3?1_000:revision*500);
    }
    assert.deepEqual(budgets,[19_500,...Array(limit-1).fill(20_000)]);
    assert.equal(signals.size,limit);
    assert.equal(frames,2*(limit-1));
    assert.deepEqual(painted,scenario==='finished'?[500,1_000,1_500,2_000,2_500,3_000,3_500,4_000]:[500,1_000]);
    assert.equal(overlay.candleAuthority?.acquisition?.state,scenario==='late'?'partial':scenario);
    if (scenario==='failed') {
      assert.match(String(failure),/공급자 조회 실패/);
      assert.equal(overlay.candleAuthority?.providerFailureReason,'공급자 조회 실패');
    } else assert.equal(failure,undefined);
    if (scenario==='finished') assert.equal(elapsed-600,25_600);
    cleanup();
    assert.equal(cancels,1);
  }
});

test('minute failure before any partial schedules a bounded retry', async () => {
  const {HistoryBackfillPending}=await import('./history-backfill');
  const start=source.indexOf('  const runDomain = useCallback(');
  const js=ts.transpile(source.slice(start,source.indexOf('\n  // 정식 경로',start)),{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.None});
  let interval!:()=>void;let retry!:()=>void;let calls=0,failed=0,applied=0;
  const deps={domainScopeSession,useCallback:(f:unknown)=>f,adapter:{market:'kr',rules:KR_RULES,intervals:{candles:60000}},
    apply:()=>{applied++;},fail:()=>{failed++;},makeCtx:()=>({code:'005930',session:'UN',timeframe:'1m'}),
    TodayResponseFence,responseStillCurrent,performance,window:{setTimeout:(f:()=>void,ms:number)=>{assert.equal(ms,5000);retry=f;return 1;},clearTimeout:()=>{},setInterval:(f:()=>void)=>{interval=f;return 1;},clearInterval:()=>{},addEventListener:()=>{},removeEventListener:()=>{}},
    document:{visibilityState:'visible',addEventListener:()=>{},removeEventListener:()=>{}},HIDDEN_VISIBILITY_STATE:'hidden',
    requestScope:{current:{identity:'005930',session:'UN',chartIdentity:'1m',executionIdentity:''}},
    DESK_HTTP_TIMEOUT_MS,deskDomainTimeoutMs,withDeskRequestTimeout,consumedMinuteIntent:{current:undefined},
    createMinuteAcquisition:()=>({cancel:()=>{}}),HistoryBackfillPending,setOverlay:()=>{},hasDisplayedCandlesRef:{current:false}};
  const runner=new Function(...Object.keys(deps),js+';return runDomain;')(...Object.values(deps));
  const cleanup=runner('candles',async()=>{calls++;if(calls===1)throw Error('first page unavailable');return {overlay:{candles:[]}};});
  await flush();assert.equal(failed,1);assert.equal(applied,0);
  interval();await flush();assert.equal(calls,1);retry();await flush();assert.equal(calls,2);assert.equal(applied,1);cleanup();
});

test('failed continuation retries and an empty partial never applies', async () => {
  const {HistoryBackfillPending}=await import('./history-backfill');
  const start=source.indexOf('  const runDomain = useCallback(');
  const js=ts.transpile(source.slice(start,source.indexOf('\n  // 정식 경로',start)),{target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.None});
  for (const received of [false,true]) {
    let calls=0,applied=0,retry:(()=>void)|undefined;
    const deps={domainScopeSession,useCallback:(f:unknown)=>f,adapter:{market:'kr',rules:KR_RULES,intervals:{}},
      apply:()=>applied++,fail:()=>{},makeCtx:()=>({code:'005930',session:'UN',timeframe:'1m'}),TodayResponseFence,responseStillCurrent,performance,
      window:{setTimeout:(f:()=>void,ms:number)=>{assert.equal(ms,5000);retry=f;return 1;},clearTimeout:()=>{},requestAnimationFrame:(f:()=>void)=>setImmediate(f),addEventListener:()=>{},removeEventListener:()=>{}},
      document:{visibilityState:'visible',addEventListener:()=>{},removeEventListener:()=>{}},HIDDEN_VISIBILITY_STATE:'hidden',
      requestScope:{current:{identity:'005930',session:'UN',chartIdentity:'1m',executionIdentity:''}},hasDisplayedCandlesRef:{current:false},
      DESK_HTTP_TIMEOUT_MS,deskDomainTimeoutMs,withDeskRequestTimeout,consumedMinuteIntent:{current:undefined},createMinuteAcquisition:()=>({cancel:()=>{}}),
      HistoryBackfillPending,setOverlay:()=>{}};
    const runner=new Function(...Object.keys(deps),js+';return runDomain;')(...Object.values(deps));
    const cleanup=runner('candles',async()=>{
      calls++;if(calls===1)return {overlay:{candles:received?[{time:1,open:1,high:1,low:1,close:1,volume:1}]:[],candleAuthority:{acquisition:{state:'partial'}}}};
      if(calls===2)throw Error('continuation failed');return {overlay:{candles:[{time:1,close:1}]}};
    });
    for(let i=0;i<5;i++)await flush();
    assert.equal(calls,2);assert.equal(applied,received?1:0,'empty partial cannot paint');assert.ok(retry);
    retry!();for(let i=0;i<3;i++)await flush();
    assert.equal(calls,3,'failed partial cannot latch the runner');assert.equal(applied,received?2:1);cleanup();
  }
});
