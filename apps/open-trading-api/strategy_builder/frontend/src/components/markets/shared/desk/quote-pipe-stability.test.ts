import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import path from "node:path";
import test from "node:test";
import ts from "typescript";
import { usDeskLiveAdapter } from "./live/us";
import {
  ORDERBOOK_PIPE_FRESHNESS_MS,
  QUOTE_PIPE_FRESHNESS_MS,
  QUOTE_STREAM_FRESHNESS_MS,
} from "./live/useDeskLiveData";
import { US_RULES } from "./live/market-rules";
import type { DeskLiveQuoteFrame } from "./live/types";

// G2 첫 미장 관측 결함(1): 프리마켓 3초 체결 공백이 연결 배지를 `실시간 연결됨`
// ↔ `최근 조회` 로 1~2초마다 깜빡였다. 원인은 배지가 3초 **데이터 신선도**만
// 봤기 때문이다. 이 테스트는 (a) 게이트웨이 하트비트가 시세 SSE 콜백까지 닿는
// 계약, (b) 30초 프리마켓 시간별 문구 변화 0회, (c) 체결 0건·실단절·피드
// 단절·세션 전환에서 거짓 `실시간 연결됨` 이 나오지 않음을 고정한다.

/* ── (a) openLsQuoteStream 계약 ─────────────────────────────────────────── */

class FakeEventSource {
  static readonly CLOSED = 2;
  static instances: FakeEventSource[] = [];
  readonly listeners = new Map<string, (event: { data: string }) => void>();
  readonly url: string;
  readyState = 1;
  onmessage: ((event: { data: string }) => void) | null = null;
  onerror: (() => void) | null = null;
  onopen: (() => void) | null = null;
  closed = false;
  constructor(url: string) {
    this.url = url;
    FakeEventSource.instances.push(this);
  }
  addEventListener(name: string, handler: (event: { data: string }) => void) {
    this.listeners.set(name, handler);
  }
  emit(name: string, payload: unknown) {
    this.listeners.get(name)?.({ data: JSON.stringify(payload) });
  }
  emitMessage(payload: unknown) {
    this.onmessage?.({ data: JSON.stringify(payload) });
  }
  close() { this.closed = true; }
}

function installSseEnvironment() {
  const oldWindow = Object.getOwnPropertyDescriptor(globalThis, "window");
  const oldSource = Object.getOwnPropertyDescriptor(globalThis, "EventSource");
  const timers = new Map<number, () => void>();
  let nextTimer = 0;
  FakeEventSource.instances = [];
  Object.defineProperty(globalThis, "window", { configurable: true, value: {
    localStorage: { getItem: () => null },
    setTimeout(fn: () => void) { const id = ++nextTimer; timers.set(id, fn); return id; },
    clearTimeout(id: number) { timers.delete(id); },
  } });
  Object.defineProperty(globalThis, "EventSource", { configurable: true, value: FakeEventSource });
  return {
    run() { for (const [id, timer] of [...timers]) { timers.delete(id); timer(); } },
    restore() {
      if (oldWindow) Object.defineProperty(globalThis, "window", oldWindow);
      else Reflect.deleteProperty(globalThis, "window");
      if (oldSource) Object.defineProperty(globalThis, "EventSource", oldSource);
      else Reflect.deleteProperty(globalThis, "EventSource");
    },
  };
}

const frame = (price: number, seq: number) => ({
  code: "AAPL",
  session_code: "premarket",
  date: "20261207",
  trade_time: "040002",
  tz: "America/New_York",
  price,
  seq,
  recv_ts: 1,
});

test("openLsQuoteStream: hb·축·구독·스냅샷·유효 틱이 onHeartbeat를 부르고 첫 onerror는 onDisconnect를 즉시 부른다", () => {
  const env = installSseEnvironment();
  let close: (() => void) | null = null;
  try {
    let heartbeats = 0;
    let disconnects = 0;
    let downs = 0;
    close = usDeskLiveAdapter.openQuoteStream!(
      { code: "AAPL", codes: ["AAPL"], session: "pre", timeframe: "1m" },
      () => {},
      () => { downs += 1; },
      () => {},
      () => {},
      () => { heartbeats += 1; },
      () => { disconnects += 1; },
    );
    const source = FakeEventSource.instances[0];
    assert.ok(source);

    // 하트비트 자체
    source.emit("hb", {});
    assert.equal(heartbeats, 1);
    // 축·구독 상태(본문 프레임)
    source.emit("axis", { axis: "premarket" });
    source.emit("subscription", { states: { AAPL: { subscription_state: "subscribed", data_state: "live" } } });
    assert.equal(heartbeats, 3, "axis/subscription 본문 프레임도 파이프 생존 신호다");
    // 스냅샷
    source.emit("snapshot", { code: "AAPL", quote: frame(250, 0) });
    assert.equal(heartbeats, 4, "snapshot 본문 프레임도 파이프 생존 신호다");
    // 유효한 tick(축 일치)
    source.onmessage?.({ data: JSON.stringify(frame(251, 1)) } as MessageEvent);
    assert.equal(heartbeats, 5, "유효 tick 도 파이프 생존 신호다");
    // 다른 세션 tick 은 버리므로 생존 신호가 아니다(데이터로 인정하지 않음).
    source.onmessage?.({ data: JSON.stringify({ ...frame(999, 2), session_code: "regular" }) } as MessageEvent);
    assert.equal(heartbeats, 5);

    // 첫 onerror — 재연결 임계 전에 즉시 파이프 생존 해제.
    assert.equal(disconnects, 0);
    source.onerror?.();
    assert.equal(disconnects, 1, "첫 onerror 가 onDisconnect 를 즉시 호출해야 한다");
    assert.equal(downs, 0, "첫 onerror 는 아직 onDown(재연결 안내)이 아니다");
  } finally {
    close?.();
    env.restore();
  }
});

/* ── 실제 훅 실행기 ─────────────────────────────────────────────────────── */

type Value = any; // eslint-disable-line @typescript-eslint/no-explicit-any

function runtime() {
  const slots: Value[] = [];
  const effects = new Map<number, { fn: () => Value; deps: Value[]; layout: boolean }>();
  const timers = new Map<number, (() => void) | { fn: () => void; delay: number }>();
  const events = new Map<string, Set<(event: Value) => void>>();
  let cursor = 0, dirty = false, timerId = 0;
  let component: () => Value;
  let output: Value;
  const same = (a: Value[], b: Value[]) => a && b && a.length === b.length && a.every((v, i) => Object.is(v, b[i]));
  const state = (initial: Value) => {
    const i = cursor++;
    if (!(i in slots)) slots[i] = typeof initial === "function" ? initial() : initial;
    return [slots[i], (next: Value) => {
      const value = typeof next === "function" ? next(slots[i]) : next;
      if (!Object.is(value, slots[i])) { slots[i] = value; dirty = true; }
    }];
  };
  const scheduleEffect = (fn: () => Value, deps: Value[], layout: boolean) => {
    const i = cursor++;
    if (!slots[i] || !same(slots[i].deps, deps)) effects.set(i, { fn, deps, layout });
  };
  const react = {
    useState: state,
    useReducer: (reducer: Value, initial: Value) => {
      const [value, set] = state(initial);
      return [value, (action: Value) => set((prev: Value) => reducer(prev, action))];
    },
    useRef: (initial: Value) => { const i = cursor++; return slots[i] ??= { current: initial }; },
    useMemo: (fn: Value, deps: Value[]) => {
      const i = cursor++;
      if (!slots[i] || !same(slots[i].deps, deps)) slots[i] = { value: fn(), deps };
      return slots[i].value;
    },
    useCallback: (fn: Value, deps: Value[]) => react.useMemo(() => fn, deps),
    useEffect: (fn: Value, deps: Value[]) => scheduleEffect(fn, deps, false),
    useLayoutEffect: (fn: Value, deps: Value[]) => scheduleEffect(fn, deps, true),
    useSyncExternalStore: (_subscribe: Value, read: Value) => { cursor++; return read(); },
  };
  const surface = {
    visibilityState: "visible",
    setInterval: (fn: () => void, delay: number) => { const id = ++timerId; timers.set(id, { fn, delay }); return id; },
    setTimeout: (fn: () => void, delay: number) => { const id = ++timerId; timers.set(id, { fn, delay }); return id; },
    clearInterval: (id: number) => timers.delete(id),
    clearTimeout: (id: number) => timers.delete(id),
    addEventListener: (name: string, fn: (event: Value) => void) => {
      if (!events.has(name)) events.set(name, new Set());
      events.get(name)!.add(fn);
    },
    removeEventListener: (name: string, fn: (event: Value) => void) => events.get(name)?.delete(fn),
  };
  const render = () => {
    for (let i = 0; i < 40; i++) {
      cursor = 0; dirty = false; effects.clear(); output = component();
      if (!dirty) return output;
    }
    throw new Error("render did not settle");
  };
  const flush = (layout?: boolean) => {
    const pending = [...effects].filter(([, effect]) => layout === undefined || effect.layout === layout);
    for (const [i] of pending) effects.delete(i);
    for (const [i] of pending) slots[i]?.cleanup?.();
    for (const [, effect] of pending) effect.fn();
  };
  return {
    react, surface, render, flush, timers,
    mount: (fn: () => Value) => { component = fn; return render(); },
    settle: async () => { for (let i = 0; i < 6; i++) { render(); flush(); await Promise.resolve(); } return render(); },
    interval: (delay: number) => {
      for (const value of timers.values()) {
        if (typeof value === "object" && value.delay === delay) return value.fn;
      }
      throw new Error(`interval ${delay} not found`);
    },
  };
}

function load(file: string, r: ReturnType<typeof runtime>, mocks: Record<string, Value>) {
  const original = path.resolve("src/components/markets/shared/desk", file);
  const js = ts.transpileModule(readFileSync(original, "utf8"), {
    compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.ReactJSX },
  }).outputText;
  const require = createRequire(original);
  const exports = {};
  new Function("require", "exports", "window", "document", js)(
    (name: string) => name === "react" ? { ...require("react"), ...r.react }
      : name in mocks ? mocks[name] : require(name), exports, r.surface, r.surface,
  );
  return exports as Value;
}

const quoteFrame = (price: number): DeskLiveQuoteFrame => ({
  code: "AAPL", price, change: 1, changeRate: 0.4, tradeVolume: 1, accVolume: 100,
  open: 249, high: 252, low: 248, strength: null, tradeTime: "04:00:02", ts: 1,
  axis: "premarket", tradeTs: 1, tradingDate: "20261207", priceBasis: "trade",
});

/** 실제 `useDeskLiveData` 훅 (+ 기본은 실제 `useDeskController`) 하네스. */
function deskHarness(mode: "controller" | "hook" = "controller") {
  const r = runtime();
  const quoteSnapshot: Value = { byCode: {}, lastFrameAt: 0, error: null, errorCodes: [] };
  const streamHandlers: Value = {};
  const adapter: Value = { market: "us", rules: US_RULES, intervals: {}, normalizeCode: (s: string) => s };
  for (const name of ["Account", "Orders", "Candles", "Technical", "Flow", "Orderbook"]) {
    adapter[`fetch${name}`] = () => new Promise(() => {});
  }
  const liveHook = load("live/useDeskLiveData.ts", r, {
    "@/hooks": { useAuth: () => ({ authenticated: true, mode: "prod", hts_id: "fixture" }), useExecutionBroker: () => ({ provider: "ls", profile: "prod", selectionRevision: 0, hydrated: true }) },
    "./registry": { deskLiveAdapterFor: () => adapter },
    "./useQuoteOnlyStream": {
      quoteLookupErrorFor: () => null,
      useQuoteOnlyStream: (options: Value) => { Object.assign(streamHandlers, options); return quoteSnapshot; },
    },
    "./request-timeout": {
      DESK_HTTP_TIMEOUT_MS: 1_000_000, US_CHART_HTTP_TIMEOUT_MS: 1_000_000, STOCK_INFO_HTTP_TIMEOUT_MS: 1_000_000,
      deskDomainTimeoutMs: () => 1_000_000, withDeskRequestTimeout: (signal: Value, read: Value) => read(signal),
    },
    "@/lib/api/market": { MINUTE_CANDLES_DEEP_LIMIT: 20000, fetchRealtimeFeedStatus: () => { throw new Error("fixture feed probe"); } },
  }).useDeskLiveData;
  const controller = load("useDeskController.ts", r, {
    "./live": {
      DESK_LIVE_DOMAIN_LABELS: {},
      useDeskLiveData: (props: Value) => liveHook(props),
    },
    "./DeskTradePanel": { useDeskOrderController: (props: Value) => props },
    "@/lib/api/session-authority": {
      SessionAuthorityLifetime: class {
        current = { state: "unavailable", reason: "fixture" } as Value;
        reset() {} value() { return this.current; }
        orderValue() { return { state: "unavailable", reason: "fixture" }; }
        refresh() { return new Promise(() => {}); }
      },
      sessionAuthorityRefreshDue: () => false,
    },
  }).useDeskController;
  const props: Value = { market: "us", code: "AAPL", session: "premarket", timeframe: "1m", enabled: true };
  if (mode === "hook") r.mount(() => liveHook(props));
  else r.mount(() => controller("us", { initialCode: "AAPL" }));
  return { r, streamHandlers, quoteSnapshot, props };
}

/** DeskPage.tsx 의 실제 연결 문구식을 그대로 실행한다(사본 금지). */
function connectionPhrase(source: string) {
  const file = ts.createSourceFile("DeskPage.tsx", source, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
  let expression: ts.Expression | undefined;
  const visit = (node: ts.Node) => {
    if (expression) return;
    if (ts.isJsxExpression(node) && node.expression && ts.isConditionalExpression(node.expression) &&
        !node.expression.getText(file).includes("<") &&
        node.expression.getText(file).includes('"실시간 연결됨"')) {
      expression = node.expression;
      return;
    }
    ts.forEachChild(node, visit);
  };
  visit(file);
  assert.ok(expression, "DeskPage 연결 문구식이 있어야 한다");
  const js = ts.transpileModule(`return (${expression.getText(file)});`, {
    compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS },
  }).outputText;
  return new Function("quoteStreamConnected", "liveDomains", js) as
    (connected: boolean, domains: string[]) => string;
}

test("30초 프리마켓: 3초 데이터 신선도는 떨어져도(주문/폴 보호) 연결 문구 변화는 0회", async (t) => {
  let now = 0;
  t.mock.method(Date, "now", () => now);
  const h = deskHarness();
  await h.r.settle();
  const phrase = connectionPhrase(readFileSync("src/components/markets/shared/desk/DeskPage.tsx", "utf8"));
  const tick = h.r.interval(500);

  // t=0 첫 체결 수신.
  h.streamHandlers.onFrames([quoteFrame(250)]);
  tick();
  h.r.render();

  const timeline: { second: number; state: string; fresh: boolean; pipe: boolean }[] = [];
  for (let second = 0; second <= 30; second++) {
    now = second * 1_000;
    // 게이트웨이 hb 는 5초마다(체결이 끊겨도 도착).
    if (second > 0 && second % 5 === 0) h.streamHandlers.onHeartbeat();
    // 실제 체결은 t=10/20/30 (4~9초 공백 포함).
    if (second > 0 && second % 10 === 0) h.streamHandlers.onFrames([quoteFrame(250 + second)]);
    tick();
    const out = h.r.render();
    timeline.push({
      second,
      state: phrase(out.quoteStreamConnected, ["quote"]),
      fresh: out.quoteStreamFresh,
      pipe: out.quoteStreamConnected,
    });
  }

  // 3초 데이터 신선도는 체결 공백에서 false 로 떨어진다(주문·평가·차트·폴 보호 불변).
  assert.equal(timeline[0].fresh, true, "첫 체결 직후 데이터 신선도는 참");
  assert.equal(timeline[4].fresh, false, "4초 공백에서 3초 신선도는 거짓");
  assert.equal(timeline[9].fresh, false);
  assert.equal(timeline[10].fresh, true, "다음 체결에서 다시 참");

  // 파이프 생존과 연결 문구는 30초 내내 참/`실시간 연결됨` 이고 변화 0회다.
  assert.ok(timeline.every(row => row.pipe), "모든 관측에서 연결 문구는 실시간 유지");
  const changes = timeline.slice(1).filter((row, i) => row.state !== timeline[i].state).length;
  assert.equal(changes, 0, `연결 문구 변화 횟수 0 (실측 ${changes})`);
  assert.ok(timeline.every(row => row.state === "실시간 연결됨"));

  // 12초 초과 hb 공백은 파이프 사망으로 떨어진다(임계는 게이트웨이 5초×2+2).
  assert.equal(QUOTE_PIPE_FRESHNESS_MS, 12_000);
  assert.equal(QUOTE_PIPE_FRESHNESS_MS, ORDERBOOK_PIPE_FRESHNESS_MS);
  assert.equal(QUOTE_STREAM_FRESHNESS_MS, 3_000);
});

test("체결 0건(hb만)·실단절·hb 12초 초과·피드 단절·세션 전환은 거짓 실시간을 만들지 않는다", async (t) => {
  let now = 0;
  t.mock.method(Date, "now", () => now);
  const h = deskHarness();
  await h.r.settle();
  const tick = h.r.interval(500);
  const run = () => { tick(); return h.r.render(); };

  // (1) BlueOcean 주간거래처럼 체결 0건: hb 만으로는 `실시간 연결됨` 금지.
  for (let second = 5; second <= 20; second += 5) {
    now = second * 1_000;
    h.streamHandlers.onHeartbeat();
  }
  assert.equal(run().quoteStreamConnected, false, "본문 프레임을 한 번도 못 받았으면 하트비트만으로 참이 아니다");

  // 첫 프레임 뒤에는 참.
  now = 21_000;
  h.streamHandlers.onFrames([quoteFrame(250)]);
  assert.equal(run().quoteStreamConnected, true);

  // (2) hb 12초 초과 미수신 → 즉시 `최근 조회`.
  now = 33_001;
  assert.equal(run().quoteStreamConnected, false, "12초 넘게 hb/프레임이 없으면 파이프 사망");

  // 다시 프레임으로 회복.
  h.streamHandlers.onFrames([quoteFrame(251)]);
  assert.equal(run().quoteStreamConnected, true);

  // (3) 실제 SSE 단절(onDisconnect) → 즉시 거짓, onDown 도 같은 즉시 해제.
  h.streamHandlers.onDisconnect();
  assert.equal(run().quoteStreamConnected, false, "첫 onerror 는 즉시 연결 해제");
  h.streamHandlers.onFrames([quoteFrame(252)]);
  assert.equal(run().quoteStreamConnected, true);
  h.streamHandlers.onDown("fixture disconnect");
  assert.equal(run().quoteStreamConnected, false, "onDown 도 즉시 해제");

  // (4) 피드 자체 단절/폐장(subscription_state) → 이 브라우저 파이프가 살아 있어도 거짓.
  h.streamHandlers.onFrames([quoteFrame(253)]);
  assert.equal(run().quoteStreamConnected, true);
  h.quoteSnapshot.states = { AAPL: { subscription_state: "feed_disconnected", data_state: "live" } };
  assert.equal(run().quoteStreamConnected, false, "feed_disconnected 는 즉시 최근 조회");
  h.quoteSnapshot.states = { AAPL: { subscription_state: "closed_session", data_state: "last_known_absent" } };
  assert.equal(run().quoteStreamConnected, false, "closed_session 도 즉시 최근 조회");

  // (5) 세션 전환(premarket → regular) 시 이전 세션 파이프 생존이 새 세션으로 새지 않는다.
  // 컨트롤러의 세션은 서버 권위에서 오므로, 훅을 직접 세션 전환시킨다.
  const session = deskHarness("hook");
  await session.r.settle();
  const sessionTick = session.r.interval(500);
  now = 40_000;
  session.streamHandlers.onFrames([quoteFrame(254)]);
  sessionTick();
  assert.equal(session.r.render().live.quotePipeAlive, true);
  session.props.session = "regular";
  session.r.render();
  session.r.flush(true);
  assert.equal(session.r.render().live.quotePipeAlive, false, "세션 전환 첫 렌더에서 파이프 생존 초기화");
});

test("DeskPage 연결 문구식: quoteStreamConnected 로만 실시간/최근 조회를 가른다", () => {
  const phrase = connectionPhrase(readFileSync("src/components/markets/shared/desk/DeskPage.tsx", "utf8"));
  assert.equal(phrase(true, ["quote"]), "실시간 연결됨");
  assert.equal(phrase(false, ["quote"]), "최근 조회");
  assert.equal(phrase(false, []), "연결 대기");
});
