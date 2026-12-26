import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test, { type TestContext } from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  chartCacheKey, DeskChartProtection, DeskMinuteSource, DEFAULT_CHART_CACHE_POLICY,
  getChartCacheSettings, type ChartCachePolicy,
} from "./minute-source";
import { ChartCacheSettingsPanel, ChartCacheUsage, saveChartCachePolicy } from "@/components/settings/ChartCacheSettingsPanel";
import { krDeskLiveAdapter } from "./kr";
import { usDeskLiveAdapter } from "./us";
import type { DeskLiveContext } from "./types";
import { readFileSync } from "node:fs";
import ts from "typescript";
import { domainScopeSession } from "./market-rules";
import { TodayResponseFence, lastRecordedIntradayPatch } from "./today-intraday";
import { responseStillCurrent } from "./chart-check";
import { DESK_HTTP_TIMEOUT_MS, deskDomainTimeoutMs, withDeskRequestTimeout } from "./request-timeout";
import { HistoryBackfillPending } from "./history-backfill";
import { unavailablePersistenceCoverage } from "@/lib/api/n7s9-lrh";
const hook = readFileSync(new URL("./useDeskLiveData.ts", import.meta.url), "utf8");
const runnerStart = hook.indexOf("  const runDomain = useCallback(");
const runnerJS = ts.transpile(hook.slice(runnerStart, hook.indexOf("\n  // 정식 경로", runnerStart)), {target:ts.ScriptTarget.ES2022,module:ts.ModuleKind.None});
const flush = () => new Promise<void>(resolve => setImmediate(resolve));

type CacheCall = { path: string; method: string; body: Record<string, unknown>; init?: RequestInit };
const krChart = chartCacheKey("kr", "A005930", undefined, "NX", "5m")!;

function cacheBrowser(t: TestContext, policy: ChartCachePolicy | null, reply?: (call: CacheCall) => Response | Promise<Response>) {
  t.mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  const oldWindow = Object.getOwnPropertyDescriptor(globalThis, "window");
  const oldDocument = Object.getOwnPropertyDescriptor(globalThis, "document");
  const oldFetch = globalThis.fetch;
  const browser = Object.assign(new EventTarget(), { localStorage: { getItem: () => null } });
  const page = Object.assign(new EventTarget(), { visibilityState: "visible" });
  Object.defineProperty(globalThis, "window", { configurable: true, value: browser });
  Object.defineProperty(globalThis, "document", { configurable: true, value: page });
  const calls: CacheCall[] = [];
  const disposers: (() => void)[] = [];
  globalThis.fetch = async (input, init) => {
    const path = new URL(String(input), "http://fixture").pathname;
    const method = init?.method ?? "GET";
    const call = { path, method, body: init?.body ? JSON.parse(String(init.body)) : {}, init };
    calls.push(call);
    if (path === "/api/settings/chart-cache" && method === "GET") return policy
      ? Response.json({ ...policy, disconnect_reclaim_sec: 180, heartbeat_interval_sec: 30, status: null })
      : Response.json({}, { status: 503 });
    assert.match(path, /^\/api\/(markets\/chart-cache\/views\/(attach|renew|detach)|system\/ops\/challenges|settings\/chart-cache)$/);
    return reply ? reply(call) : Response.json({ attached: true, renewed: true });
  };
  t.after(() => {
    disposers.forEach(dispose => dispose());
    globalThis.fetch = oldFetch;
    if (oldWindow) Object.defineProperty(globalThis, "window", oldWindow);
    else Reflect.deleteProperty(globalThis, "window");
    if (oldDocument) Object.defineProperty(globalThis, "document", oldDocument);
    else Reflect.deleteProperty(globalThis, "document");
  });
  return {
    calls, emit: (event: string) => browser.dispatchEvent(new Event(event)),
    visible: (visible: boolean) => {
      page.visibilityState = visible ? "visible" : "hidden";
      page.dispatchEvent(new Event("visibilitychange"));
    },
    advance: async (ms: number) => { t.mock.timers.tick(ms); await flush(); },
    open: (owner = new DeskChartProtection(), keys = [krChart]) => {
      const dispose = owner.open(keys);
      let active = true;
      const close = () => { if (active) { active = false; dispose(); } };
      disposers.push(close);
      return close;
    },
    actions: (action: string) => calls.filter(call => call.path.endsWith("/views/" + action)),
  };
}

test("chart cache close_only keeps a hidden view and detaches on pagehide and unmount", async t => {
  const env = cacheBrowser(t, null); // A failed settings read uses the default.
  const close = env.open();
  await flush();
  const first = env.actions("attach")[0].body;
  assert.match(String(first.view_id), /^[a-zA-Z0-9_-]{1,48}$/);
  assert.deepEqual(first.keys, [{ market: "kr", symbol: "005930", axis: "NX", session: "NX", timeframe: "5m", adjusted: false }]);
  env.visible(false);
  await env.advance(29_999);
  assert.equal(env.actions("renew").length, 0);
  await env.advance(1);
  assert.deepEqual(env.actions("renew")[0].body, { view_id: first.view_id, generation: first.generation });
  assert.equal(env.actions("detach").length, 0);
  env.emit("pagehide");
  const detach = env.actions("detach")[0];
  assert.deepEqual(detach.body, { view_id: first.view_id, generation: first.generation });
  assert.equal(detach.init?.keepalive, true);
  assert.equal(detach.init?.credentials, "same-origin");
  assert.equal(new Headers(detach.init?.headers).get("x-wts-request"), "1");
  env.emit("pageshow");
  await flush();
  assert.equal(env.actions("attach")[1].body.generation, Number(first.generation) + 1);
  close();
  const unmount = env.actions("detach")[1];
  assert.equal(unmount.init?.keepalive, true);
  assert.equal(new Headers(unmount.init?.headers).get("x-wts-request"), "1");
  const count = env.calls.length;
  env.emit("online"); env.visible(true);
  await env.advance(60_000);
  assert.equal(env.calls.length, count, "cleanup removes timers and listeners");
});

for (const release_policy of ["on_hide", "idle_ttl"] as const) test(`chart cache ${release_policy} releases and restores just the visible view`, async t => {
  const env = cacheBrowser(t, { release_policy, idle_ttl_sec: release_policy === "idle_ttl" ? 300 : null });
  env.open();
  await flush();
  const first = env.actions("attach")[0].body;
  env.visible(false);
  if (release_policy === "idle_ttl") {
    await env.advance(299_000);
    assert.equal(env.actions("detach").length, 0);
    env.visible(true);
    await env.advance(1_000);
    assert.equal(env.actions("detach").length, 0, "return before expiry cancels the idle timer");
    env.visible(false);
    await env.advance(300_000);
  }
  assert.deepEqual(env.actions("detach").map(call => call.body), [{ view_id: first.view_id, generation: first.generation }]);
  const count = env.actions("renew").length;
  env.emit("online");
  await env.advance(30_000);
  assert.equal(env.actions("renew").length, count);
  assert.equal(env.actions("attach").length, 1);
  env.visible(true);
  await flush();
  assert.deepEqual(env.actions("attach")[1].body, { ...first, generation: Number(first.generation) + 1 });
});

test("chart cache expired renew atomically reattaches only the expired view", async t => {
  const expired: { viewId: unknown } = { viewId: undefined };
  const env = cacheBrowser(t, DEFAULT_CHART_CACHE_POLICY, call => Response.json(
    call.path.endsWith("/renew") && call.body.view_id === expired.viewId ? { renewed: false, expired: true } : { attached: true },
  ));
  env.open();
  const other = chartCacheKey("us", "AAPL", "NAS", "after", "D")!;
  assert.deepEqual(other, { market: "us", symbol: "AAPL", axis: "NAS", session: "regular", timeframe: "D", adjusted: true });
  env.open(undefined, [other]);
  await flush();
  const [first, second] = env.actions("attach").map(call => call.body);
  expired.viewId = first.view_id;
  await env.advance(30_000);
  assert.notEqual(first.view_id, second.view_id);
  assert.deepEqual(env.actions("attach").map(call => call.body), [
    first, second, { ...first, generation: Number(first.generation) + 1 },
  ]);
  assert.equal(env.actions("detach").length, 0);
});

test("chart cache switches coordinates and fences a late attach with its old generation", async t => {
  let finish!: (response: Response) => void;
  const late = new Promise<Response>(resolve => { finish = resolve; });
  const env = cacheBrowser(t, DEFAULT_CHART_CACHE_POLICY, call =>
    call.path.endsWith("/attach") && call.body.generation === 1 ? late : Response.json({ attached: true }));
  const owner = new DeskChartProtection();
  const close = env.open(owner);
  await flush();
  close();
  env.open(owner, [{ ...krChart, timeframe: "D" }]);
  await flush();
  finish(Response.json({ attached: true }));
  await flush();
  const [first, second] = env.actions("attach").map(call => call.body);
  assert.equal(second.view_id, first.view_id);
  assert.equal(second.generation, Number(first.generation) + 1);
  assert.deepEqual(env.actions("detach").map(call => call.body), [
    { view_id: first.view_id, generation: first.generation },
    { view_id: first.view_id, generation: first.generation },
  ]);
  env.emit("online");
  await flush();
  assert.deepEqual(env.actions("attach")[2].body, { ...second, generation: Number(second.generation) + 1 });
  assert.equal(env.calls.filter(call => call.method === "GET").length, 1);
});

test("chart cache desk binding protects the selected direct US period", () => {
  const start = hook.indexOf("  const [chartProtection]");
  const effect = hook.slice(start, hook.indexOf("  const makeCtx", start));
  const bind = new Function("useState", "useEffect", "DeskChartProtection", "chartCacheKey",
    "market", "code", "exchange", "session", "timeframe", "enabled", "entryVisible", "readOnlyProduct", "productPending", "webSession", effect);
  const selected: unknown[] = [];
  bind(() => [{ open: (keys: unknown) => selected.push(keys) }], (fn: () => void) => fn(),
    DeskChartProtection, chartCacheKey, "us", "AAPL", "NYS", "after", "5m", true, true, false, false,
    { state: "authenticated" });
  const key = { market: "us", symbol: "AAPL", axis: "NYS", session: "all", timeframe: "5m", adjusted: false };
  assert.deepEqual(selected, [[key]]);
});

test("chart cache desk binding never opens a view for a read-only ELW six-character code", () => {
  const start = hook.indexOf("  const [chartProtection]");
  const effect = hook.slice(start, hook.indexOf("  const makeCtx", start));
  const bind = new Function("useState", "useEffect", "DeskChartProtection", "chartCacheKey",
    "market", "code", "exchange", "session", "timeframe", "enabled", "entryVisible", "readOnlyProduct", "productPending", "webSession", effect);
  const selected: unknown[] = [];
  bind(() => [{ open: (keys: unknown) => selected.push(keys) }], (fn: () => void) => fn(),
    DeskChartProtection, chartCacheKey, "kr", "57JBHH", undefined, "all", "1d", true, true, true, false,
    { state: "authenticated" });
  assert.deepEqual(selected, []);
});

test("chart cache desk binding opens no view for a 57JBHH direct URL while the product class is pending", () => {
  const start = hook.indexOf("  const [chartProtection]");
  const effect = hook.slice(start, hook.indexOf("  const makeCtx", start));
  const bind = new Function("useState", "useEffect", "DeskChartProtection", "chartCacheKey",
    "market", "code", "exchange", "session", "timeframe", "enabled", "entryVisible", "readOnlyProduct", "productPending", "webSession", effect);
  const opened: unknown[] = [];
  const run = (productPending: boolean) => bind(() => [{ open: (keys: unknown) => opened.push(keys) }], (fn: () => void) => fn(),
    DeskChartProtection, chartCacheKey, "kr", "57JBHH", undefined, "J", "D", true, true, false, productPending,
    { state: "authenticated" });
  run(true);
  assert.equal(opened.length, 0);
  run(false);
  assert.equal(opened.length, 1);
});

test("chart cache settings load and save through the session challenge and show Korean usage states", async t => {
  const env = cacheBrowser(t, DEFAULT_CHART_CACHE_POLICY, call => Response.json(call.path.endsWith("/challenges")
    ? { challenge_id: "chart-fixture-challenge" } : {}));
  assert.equal((await getChartCacheSettings()).release_policy, "close_only");
  await saveChartCachePolicy({ release_policy: "idle_ttl", idle_ttl_sec: 900 });
  const [, challenge, patch] = env.calls;
  assert.deepEqual([challenge.path, patch.path, patch.method], ["/api/system/ops/challenges", "/api/settings/chart-cache", "PATCH"]);
  assert.deepEqual(challenge.body.scope, { request_id: "settings:chart-cache" });
  assert.equal(challenge.body.operation_class, "chart_cache_settings_update");
  assert.deepEqual(patch.body, { release_policy: "idle_ttl", idle_ttl_sec: 900,
    idempotency_key: challenge.body.idempotency_key, challenge_id: "chart-fixture-challenge" });
  for (const call of [challenge, patch]) {
    assert.equal(new Headers(call.init?.headers).get("x-wts-request"), "1");
    assert.equal(new Headers(call.init?.headers).get("authorization"), null);
  }
  assert.match(renderToStaticMarkup(createElement(ChartCacheSettingsPanel)), /화면을 닫을 때만 보호 해제/);
  const usage = renderToStaticMarkup(createElement(ChartCacheUsage, {
    status: { used_bytes: 32, protected_bytes: 31, limit_bytes: 30, protected_overflow: true }, unavailable: false,
  }));
  assert.match(usage, /32 B.*31 B.*30 B.*저장 한도를 초과했습니다/);
  const unavailable = renderToStaticMarkup(createElement(ChartCacheUsage, { status: null, unavailable: true }));
  assert.match(unavailable, /확인할 수 없습니다/);
  assert.doesNotMatch(unavailable, /0 B/);
});

const hash = "a".repeat(64);
for (const market of ["kr", "us"] as const) test(`${market} three regular-session minutes reuse the received source without changing the today curve`, async t => {
  const oldFetch = globalThis.fetch, oldPerformance = globalThis.performance, oldNow = Date.now;
  let elapsed = 0, minute = 0, calls = 0, phase = "before", reader = "main", tailState = "applied", omitCheck = false;
  const first = Date.parse(market === "kr" ? "2026-11-06T00:00:00Z" : "2026-11-06T14:30:00Z") / 1000;
  const asOf = () => first + (240 + minute) * 60;
  Object.defineProperty(globalThis, "performance", { configurable: true, value: { now: () => elapsed } });
  Date.now = () => asOf() * 1000;
  t.after(() => { globalThis.fetch = oldFetch; Date.now = oldNow; Object.defineProperty(globalThis, "performance", { configurable: true, value: oldPerformance }); });
  const raw = () => Array.from({length:240+minute},(_,i)=>{
    const o=i===10?999:100+i, c=o+(minute>=2&&i===239?7:0);
    return {ts:first+i*60,ts_end:first+(i+1)*60,o,h:Math.max(o,c)+2,l:o-2,c,v:i===10?0:1,finality:"final",trading_date:"2026-11-06",session:"regular"};
  }).filter((_,i)=>i!==100); // A real omission must remain distinct from the provider V=0 row.
  // The mock provider builds its own requested-period response from the fixture trades.
  const providerBars = (input: ReturnType<typeof raw>, span: number) => {
    const buckets=new Map<number,ReturnType<typeof raw>>();
    for(const row of input){const ts=Math.floor(row.ts/span)*span;buckets.set(ts,[...(buckets.get(ts)??[]),row]);}
    return [...buckets].map(([ts,rows])=>{
      const traded=rows.filter(r=>r.v>0), priced=traded.length?traded:[rows.at(-1)!];
      return {...rows[0],ts,ts_end:ts+span,o:priced[0].o,h:Math.max(...priced.map(r=>r.h)),l:Math.min(...priced.map(r=>r.l)),c:priced.at(-1)!.c,v:rows.reduce((n,r)=>n+r.v,0)};
    });
  };
  const context = () => ({as_of:new Date(asOf()*1000).toISOString(),trading_date:"2026-11-06",
    window:{start_ts:first,end_ts:first+23400},execution_windows:[{venue:"krx",window_ref:"regular",start_ts:first,end_ts:first+22800,emission:"Continuous"}],
    window_status:"available",coverage_status:"complete",continuity:[{ts:first+100*60,state:"gap"}]});
  const wire = (symbol:string,limit:number,period:string,periodic:boolean,bars=raw(),observed=bars) => {
    const end=asOf();
    const win={session:"regular",trading_date:"2026-11-06",window_start:first,window_end:end,first_trade_ts:first,
      api_authority_before:end,complete:true,pagination_complete:true,session_start_reached:true,supply_policy_clear:true,parsing_ok:true};
    const observation={contract:"uc2_api_observation_v1",request_generation:end,api_authority_before:end,provider_as_of:null,
      provider_as_of_reason:"provider_asof_unknown",completed_at:end,sessions:[{...win,reached_start:first,reached_end:end,reason:"api_observed",request_generation:end,
        provider_as_of:null,provider_as_of_reason:"provider_asof_unknown",completed_at:end,observed_one_minute_count:bars.length,verified_no_trade_count:0}]};
    return {symbol,period,venue:market==="kr"?"krx":"unified",bar_labeling:"interval_start",candles:bars,error:"",empty_kind:null,
      current_bar_state:"not_expected",live_leg_outcome:"bars",state_as_of:new Date(end*1000).toISOString(),
      cache:{expires_at:end+20,client_ttl_sec:20},count:bars.length,total_count:bars.length,truncated:false,
      minute_display:{api_authority_before:end,sessions:[win],minutes:observed.map(b=>({candle:{ts:b.ts,open:b.o,high:b.h,low:b.l,close:b.c,volume:b.v},session:"regular",trading_date:"2026-11-06",finality:"final"}))},
      today_context:context(),
      desk_chart:{schema_version:1,view:"desk_all_sessions_v1",state:"available",reason:"raw_source_observation",
        request:{symbol,exchange:"NAS",period:market==="kr"?"1m":period,days:1,to:null,limit,include_today:true,session:"all",view:"desk_all_sessions_v1"},
        request_generation:hash,content_generation:null,as_of:end,valid_until:null,retry_at:null,dispatch:market==="kr"?"own":"native",range:null,windows:[],forming:null,
        authority:{schema_version:1,market:"us",exchange:"NAS",state:"unknown",reason:"calendar_unverified",as_of:end,valid_until:end+30,
          active_session:null,trading_date:null,session_start_ts:null,calendar_state:"unverified",basis:"unverified",slot_generation:hash,calendar_generation:null,authority_generation:null},
        generations:{calendar:null,slot:null,source:null,evidence:null,policy:"fixture"},rows:[],unconfirmed_count:0,confirmed_session_counts:{regular:bars.length},api_observation:observation,
        ...(periodic&&!omitCheck?{periodic_check:{contract:"uc4_periodic_check_v1",state:tailState,reason:"tail_connected",pages:1,boundary_advanced:true,
          prior_request_generation:end-60,prior_api_authority_before:end-60,request_generation:end,api_authority_before:end,
          tail_reached_start:end-180,confirmed_from:first,confirmed_to:end,corrected:{matched:2,price_mismatch:minute>=2?1:0,api_only:1,prior_only:0},newly_authoritative_rows:1,journal_id:null}}:{}),
        observed_rows:bars.map((b,base_index)=>({base_index,row_content_generation:hash,ts:b.ts,ts_end:b.ts_end,market_session:"regular",attribution:"confirmed",reason:"raw_source_observation",native_verified:false,price_basis:"raw"}))},
    };
  };
  const events: {phase:string;reader:string;minute:number;kind:string;pages:number}[]=[];
  const prefixes=new Map<string,ReturnType<typeof raw>>();
  const providerPage=(rows:ReturnType<typeof raw>,cursor:number)=>{
    calls++;
    return {rows:rows.slice(cursor,cursor+60),next:cursor+60<rows.length?cursor+60:null};
  };
  globalThis.fetch=async input=>{
    const u=new URL(String(input),"http://fixture");
    if(!u.pathname.includes("candles"))return Response.json({data:{configured:true,entries:[]}});
    const symbol=u.pathname.split("/").at(-1)!;
    const period=u.searchParams.get("period")!;
    if(period==="D")return Response.json({symbol,period:"D",candles:[],error:"",current_bar_state:"not_expected",live_leg_outcome:"no_row"});
    const periodic=u.searchParams.get("validation")==="periodic";
    // The fixture invokes its provider page reader and consumes those rows;
    // counts do not come from an HTTP provider_calls field or a fixed formula.
    const today=u.searchParams.get("window")==="today";
    if (market === "us") assert.ok(period === "3m" || period === "5m", period);
    const span = Number.parseInt(period, 10) * 60;
    const rows = market === "us" ? providerBars(raw(), span).filter(bar => bar.ts_end <= asOf()) : raw();
    const available=periodic?rows.slice(-3):rows.filter(b=>market!=="kr"||today||minute===0||b.ts!==first+5*60);
    const received:ReturnType<typeof raw>=[];let pages=0,cursor:number|null=0;
    while(cursor!=null){const page=providerPage(available,cursor);pages++;received.push(...page.rows);cursor=page.next;}
    events.push({phase,reader,minute,kind:periodic?"connected-tail":today?"today-full":`full-${period}`,pages});
    if(market==="kr"&&today){
      const candles=providerBars(received,180).map(({ts,o,h,l,c,v})=>({ts,o,h,l,c,v}));
      return Response.json({...wire(symbol,400,"3m",false),...context(),candles});
    }
    const id=`${phase}:${symbol}:${period}`;
    const prior=prefixes.get(id)??[];
    if(periodic)assert.ok(received.some(row=>row.ts===prior.at(-1)?.ts),"the fixture tail must reach its previous prefix");
    const merged=[...new Map([...prior,...received].map(row=>[row.ts,row])).values()].sort((a,b)=>a.ts-b.ts);
    if(!periodic||(!omitCheck&&tailState==="applied"))prefixes.set(id,merged);
    return Response.json(wire(symbol,Number(u.searchParams.get("limit")??400),period,periodic,merged,received));
  };
  const adapter=market==="kr"?krDeskLiveAdapter:usDeskLiveAdapter;
  const results: unknown[][]=[];const counts: {aux:number;total:number}[]=[];
  for(const reuse of [false,true]){
    elapsed=0;minute=0;reader="main";phase=reuse?"after":"before";
    const source=new DeskMinuteSource(market);
    const ctx:DeskLiveContext={code:market==="kr"?(reuse?"081112":"081111"):(reuse?"AUXAFT":"AUXBEF"),exchange:"NAS",session:market==="kr"?"J":"regular",timeframe:market==="kr"?"1m":"3m",candleLimit:400,...(reuse?{minuteSource:source}:{})};
    let interval!:()=>void, applied=0;const failures:unknown[]=[];
    const deps={domainScopeSession,useCallback:(f:unknown)=>f,adapter:{market,rules:adapter.rules,intervals:{candles:market==="kr"?60000:180000}},
      makeCtx:()=>({...ctx,...(market==="us"&&minute===3?{chartValidation:"periodic" as const}:{})}),
      apply:()=>applied++,fail:(_d:unknown,e:unknown)=>failures.push(e),TodayResponseFence,responseStillCurrent,performance,
      window:{setInterval:(f:()=>void)=>{interval=f;return 1;},clearInterval:()=>{},clearTimeout:()=>{},addEventListener:()=>{},removeEventListener:()=>{}},
      document:{visibilityState:"visible",addEventListener:()=>{},removeEventListener:()=>{}},HIDDEN_VISIBILITY_STATE:"hidden",
      requestScope:{current:{identity:ctx.code,session:ctx.session,chartIdentity:ctx.timeframe,executionIdentity:""}},hasDisplayedCandlesRef:{get current(){return applied>0;}},
      DESK_HTTP_TIMEOUT_MS,deskDomainTimeoutMs,withDeskRequestTimeout,consumedMinuteIntent:{current:undefined},
      createMinuteAcquisition:()=>({cancel:()=>{},read:(url:string,options:unknown,read:(url:string,options:unknown)=>Promise<unknown>)=>read(url,options)}),HistoryBackfillPending,lastRecordedIntradayPatch,setOverlay:()=>{}};
    const runner=new Function(...Object.keys(deps),runnerJS+";return runDomain;")(...Object.values(deps));
    const stop=runner("candles",adapter.fetchCandles);
    for(let i=0;i<30&&applied<1&&!failures.length;i++)await flush();
    assert.deepEqual(failures,[]);assert.equal(applied,1,"actual main runner published the initial source");
    const baseline=calls;let aux=0;const samples:unknown[]=[];
    for(minute=1;minute<=3;minute++){
      elapsed=minute*60000;
      if(market==="kr"||minute===3){reader="main";const previous:number=applied;interval();for(let i=0;i<30&&applied===previous&&!failures.length;i++)await flush();assert.deepEqual(failures,[]);assert.equal(applied,previous+1);}
      const prior=calls;reader="aux";
      const patch=await adapter.fetchIntraday!(ctx);
      if(market==="us"&&reuse&&minute===3)assert.equal(calls,prior,"the 3m panel reuses the latest main response");
      aux+=calls-prior;samples.push(patch.overlay.intraday?.points);
    }
    counts.push({aux,total:calls-baseline});results.push(samples);
    reader="safety";
    if(reuse&&market==="kr"){
      let auxTimer!:()=>void,auxApplied=0;
      const followDeps={...deps,adapter:{market,rules:adapter.rules,intervals:{intraday:60000}},
        apply:()=>auxApplied++,window:{...deps.window,setTimeout:()=>1,setInterval:(f:()=>void)=>{auxTimer=f;return 1;}}};
      const followRunner=new Function(...Object.keys(followDeps),runnerJS+";return runDomain;")(...Object.values(followDeps));
      const stopAux=followRunner("intraday",adapter.fetchIntraday);
      for(let i=0;i<30&&auxApplied<1&&!failures.length;i++)await flush();
      assert.deepEqual(failures,[]);assert.equal(auxApplied,1);
      const before=calls;auxTimer();await flush();assert.equal(auxApplied,1,"independent timer cannot recalculate while following main");assert.equal(calls,before);
      const previous:number=applied;interval();
      for(let i=0;i<30&&(applied===previous||auxApplied<2)&&!failures.length;i++)await flush();
      assert.deepEqual(failures,[]);assert.equal(applied,previous+1);assert.equal(auxApplied,2,"actual runner recomputes immediately after the new main source");
      stopAux();
    }
    if(reuse){
      assert.equal(market==="kr"?await source.read({...ctx,session:"NX"},"kr"):await source.read({...ctx,code:"OTHER"},"us"),undefined,"another scope cannot reuse this source");
      let release!:()=>void;const gate=new Promise<void>(resolve=>{release=resolve;});
      const pending=source.trackMain(ctx,async()=>{await gate;return adapter.fetchCandles({...ctx,minuteStartedAt:elapsed});});
      const abort=new AbortController();
      const waiting=market==="kr"?source.read({...ctx,signal:abort.signal},"kr"):source.read({...ctx,signal:abort.signal},"us");
      abort.abort();await assert.rejects(waiting,/취소|abort/i);release();await pending;
      if(market==="kr"){
        const late=wire(ctx.code,400,"1m",false) as unknown as import("@/lib/api/market").MinuteCandlesResponse;
        late.today_context!.as_of=new Date((asOf()+50)*1000).toISOString();
        source.offer(ctx,{market:"kr",value:late});elapsed+=20000;
        assert.equal(await source.read(ctx,"kr"),undefined,"a previous API minute cannot be reused merely because it is younger than 55s");
        const overnight=wire(ctx.code,400,"1m",false) as unknown as import("@/lib/api/market").MinuteCandlesResponse;
        overnight.today_context!.as_of="2026-11-06T14:59:50Z";
        source.offer(ctx,{market:"kr",value:overnight});elapsed+=11000;
        assert.equal(await source.read(ctx,"kr"),undefined,"server day boundary beats the otherwise fresh 55s source");
      }
      if(market==="us"){
        assert.equal(await source.read({...ctx,usAuthority:{trading_date:"2026-11-09"} as NonNullable<DeskLiveContext["usAuthority"]>},"us"),undefined,"a new server trading date cannot reuse the previous source");
        elapsed+=60000;omitCheck=true;
        await assert.rejects(adapter.fetchIntraday!(ctx),/꼬리 연결/);
        omitCheck=false;tailState="prefix_not_connected";
        await assert.rejects(adapter.fetchIntraday!(ctx),/꼬리 연결/);
        tailState="applied";
      }
    }
    stop();
    // A missing/other chart is the original route, not a stale source from the former owner.
    reader="no-main";const prior=calls;await adapter.fetchIntraday!(ctx);assert.ok(calls>prior,"no main owner must keep the original provider route");
  }
  assert.deepEqual(results[1],results[0],"all OHLCV, time, gap and point values remain identical across all three minutes");
  if (market === "kr") {
    assert.ok(counts[0].aux>=12,JSON.stringify(counts));
    assert.ok(counts[1].aux<=3,JSON.stringify(counts));
  } else {
    assert.deepEqual(counts, [{aux:6,total:7}, {aux:2,total:3}]);
    const source = new DeskMinuteSource("us");
    const ctx: DeskLiveContext = {code:"AUXSPLIT",exchange:"NAS",session:"regular",timeframe:"5m",candleLimit:400,minuteSource:source};
    const stop = source.activate(ctx);
    const before = events.length;
    const main = await source.trackMain(ctx, () => usDeskLiveAdapter.fetchCandles(ctx));
    const aux = await usDeskLiveAdapter.fetchIntraday!(ctx);
    assert.deepEqual(events.slice(before).map(event => event.kind), ["full-5m", "full-3m"]);
    assert.equal(main.overlay.candles?.[1].time, first + 300);
    assert.equal(aux.overlay.intraday?.points?.length, providerBars(raw(), 180).filter(bar => bar.ts_end <= asOf()).length);
    stop();
  }
  assert.ok(counts[1].total<counts[0].total,JSON.stringify(counts));
  t.diagnostic(JSON.stringify({market,counts,events}));
});

test("KR main-update following removes fallback in all four timer phases", async t => {
  const originalFetch=globalThis.fetch, originalPerformance=globalThis.performance;let elapsed=0,base=0,fallback=0;
  Object.defineProperty(globalThis,"performance",{configurable:true,value:{now:()=>elapsed}});
  t.after(()=>{globalThis.fetch=originalFetch;Object.defineProperty(globalThis,"performance",{configurable:true,value:originalPerformance});});
  const date="2026-11-06", start=Date.parse("2026-11-06T04:00:00Z");
  globalThis.fetch=async input=>{
    assert.match(String(input),/window=today/);fallback++;
    return Response.json({source:"phase-fixture",venue:"krx",period:"3m",error:"",trading_date:date,as_of:new Date(base+elapsed).toISOString(),
      window:{start_ts:null,end_ts:null},execution_windows:[],window_status:"calendar_unavailable",coverage_status:"partial",
      candles:[{ts:Math.floor((base+elapsed)/180000)*180,o:100,h:100,l:100,c:100,v:1}]});
  };
  const table:unknown[]=[];
  for(const follow of [false,true])for(const [second,auxOffset,responseDelay,oldFallback] of [[10,3,8,0],[58,1,8,0],[58,3,8,3],[0,56,8,3]]){
    elapsed=0;fallback=0;base=start+second*1000;
    const source=new DeskMinuteSource("kr"),ctx:DeskLiveContext={code:"081120",session:"J",timeframe:"1m",minuteSource:source};
    const stop=source.activate(ctx);let projected:Promise<import("./types").DeskDomainPatch>|undefined, notifications=0,timerCalculations=0;
    const unsubscribe=follow?source.observeMain(()=>{notifications++;projected=krDeskLiveAdapter.fetchIntraday!({...ctx,minuteStartedAt:elapsed});}):()=>{};
    const values:number[]=[];
    for(let poll=0;poll<3;poll++){
      const mainAt=poll*60000,asOf=base+mainAt,ts=Math.floor(asOf/60000)*60-60;
      const value:import("@/lib/api/market").MinuteCandlesResponse={source:"phase-fixture",venue:"krx",period:"1m",error:"",aftermarket_support:null,persistenceCoverage:unavailablePersistenceCoverage("fixture"),
        candles:[{ts,o:100,h:100,l:100,c:100,v:1}],
        minute_display:{api_authority_before:Math.floor(asOf/60000)*60,sessions:[],minutes:[{candle:{ts,open:100,high:100,low:100,close:100,volume:1},session:"regular",trading_date:date,finality:"final"}]},
        today_context:{trading_date:date,as_of:new Date(asOf).toISOString(),window:{start_ts:null,end_ts:null},execution_windows:[],window_status:"calendar_unavailable",coverage_status:"partial"}};
      elapsed=mainAt+responseDelay*1000;
      await source.trackMain({...ctx,minuteStartedAt:mainAt},async()=>{source.offer({...ctx,minuteStartedAt:mainAt},{market:"kr",value});});
      let result=follow?await projected:undefined;
      elapsed=mainAt+Math.max(auxOffset,responseDelay)*1000;
      if(!source.followsMain(ctx)){timerCalculations++;result=await krDeskLiveAdapter.fetchIntraday!({...ctx,minuteStartedAt:mainAt+auxOffset*1000});}
      values.push(result?.overlay.intraday?.points?.[0]?.value??NaN);
    }
    assert.equal(fallback,follow?0:oldFallback);assert.deepEqual(values,[100,100,100]);
    assert.equal(timerCalculations,follow?0:3);assert.equal(notifications,follow?3:0);
    table.push({followMain:follow,mainOpen:true,mainRequestSecond:second,auxRequestOffsetSeconds:auxOffset,mainResponseSeconds:responseDelay,polls:3,fallbacks:fallback,notifications,timerCalculations,values});
    if(follow){
      await assert.rejects(source.trackMain(ctx,async()=>{throw Error("main source failed");}),/source failed/);
      assert.equal(source.followsMain(ctx),false,"an unusable main result restores the original timer fallback");
      const before=fallback;await krDeskLiveAdapter.fetchIntraday!({...ctx,minuteStartedAt:elapsed});assert.equal(fallback,before+1);
    }
    unsubscribe();stop();
  }
  t.diagnostic(JSON.stringify({regularPhaseTable:table}));
});
