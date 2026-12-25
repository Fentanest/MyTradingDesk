import "@/test-support/network-isolation";
import {US_CHART_CHECK_DEFAULT_MS} from "./live/chart-check";
import { HistoryBackfillPending } from "./live/history-backfill";
import { deskDomainTimeoutMs, DESK_HTTP_TIMEOUT_MS, US_CHART_HTTP_TIMEOUT_MS } from "./live/request-timeout";
import { ORDER_RESULT_LOCK_MESSAGE, lockOrderResult, clearOrderResultLock, readOrderResultLock, orderResultLockKey } from "./order-result-lock";
import { createListenerHub } from "@/generated/frontend-shared/utils/listener-hub";
import { formatMutationErrorMessage } from "@/lib/api/mutation-error";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import path from "node:path";
import test from "node:test";
import ts from "typescript";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { domesticWatchlistRevision, normalizeTrendEntries } from "@/lib/api/trend-recorder";
import { ApiError } from "@/lib/api/client";
import { SessionAuthorityLifetime, receiveDisplaySessionAuthority, sessionAuthorityRefreshDue, type SessionAuthority } from "@/lib/api/session-authority";
import { deskOrderEventPrice, sessionAuthorityGatesPrice } from "./live/order-event-price";
import { executeOrder, getOrderBuyable, modifyOrder } from "@/lib/api/orders";
import { checkWebSession, endWebSession } from "@/lib/api/web-session";
import { normalizeDomesticOrderCode, normalizeDomesticStockCode, normalizeDomesticStockCodeWithPrefix } from "@/lib/domestic-stock-code";
import { executionBrokerLabel, normalizeExecutionBrokerProvider } from "@/types/execution";
import { buildAccountPatch, buildOrdersPatch, mapAccountHoldings, mergeOrderRows, mapDeskOrder, pendingDeskOrderStatus, orderTimeLabel, requireDeskOrderRows } from "./live/domain-factories";
import { errorMessage } from "./live/types";
import { quoteLookupErrorFor } from "./live/useQuoteOnlyStream";
import { KR_RULES, US_RULES } from "./live/market-rules";
import { buildEmptyDeskLiveStatus } from "./live/types";
import { DeskWatchlistSidebar } from "./DeskPanels";
import { KR_PRESENTATION } from "./presentation";

// Execute the actual hooks with deterministic hook scheduling and deferred read
// responses, including the render before passive effects. No DOM or network.
// This follows the source-execution tests already used by account-orders-skeleton.
// eslint-disable-next-line @typescript-eslint/no-explicit-any
type Value = any;
function deferred() {
  let resolve!: (value: Value) => void;
  let reject!: (error: Error) => void;
  const promise = new Promise<Value>((yes, no) => { resolve = yes; reject = no; });
  return { promise, resolve, reject };
}
function runtime() {
  const slots: Value[] = [];
  const effects = new Map<number, { fn: () => Value; deps: Value[]; layout: boolean }>();
  const timers = new Map<number, () => void>();
  const timerDelays = new Map<number, number>();
  const events = new Map<string, Set<(event: Value) => void>>();
  let cursor = 0, dirty = false, timerId = 0, defer = false;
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
    useDeferredValue: (value: Value) => {
      const i = cursor++;
      if (!(i in slots) || !defer) slots[i] = value;
      return slots[i];
    },
    useSyncExternalStore: (_subscribe: Value, read: Value) => { cursor++; return read(); },
  };
  const surface = {
    visibilityState: "visible",
    setInterval: (fn: () => void) => { timers.set(++timerId, fn); return timerId; },
    setTimeout: (fn: () => void, delay: number) => { timers.set(++timerId, fn); timerDelays.set(timerId, delay); return timerId; },
    clearInterval: (id: number) => timers.delete(id),
    clearTimeout: (id: number) => timers.delete(id),
    addEventListener: (name: string, fn: (event: Value) => void) => {
      if (!events.has(name)) events.set(name, new Set());
      events.get(name)!.add(fn);
    },
    removeEventListener: (name: string, fn: (event: Value) => void) => events.get(name)?.delete(fn),
  };
  const render = () => {
    for (let i = 0; i < 30; i++) {
      cursor = 0; dirty = false; effects.clear(); output = component();
      if (!dirty) return output;
    }
    throw new Error("render did not settle");
  };
  const flush = (layout?: boolean) => {
    const pending = [...effects].filter(([, effect]) => layout === undefined || effect.layout === layout);
    for (const [i] of pending) effects.delete(i);
    for (const [i] of pending) slots[i]?.cleanup?.();
    for (const [i, effect] of pending) slots[i] = { deps: effect.deps, cleanup: effect.fn() };
  };
  return {
    react, surface, render, flush, timers, timerDelays,
    seedOrderError: (error: string) => { const order = slots.find(value => value?.side && value?.priceType); assert.ok(order); order.error = error; },
    mount: (fn: () => Value) => { component = fn; return render(); },
    defer: (value: boolean) => { defer = value; },
    key: (key: string) => events.get("keydown")?.forEach(fn => fn({ key })),
    settle: async () => { for (let i = 0; i < 12; i++) { render(); flush(); await Promise.resolve(); } return render(); },
  };
}
function load(file: string, r: ReturnType<typeof runtime>, mocks: Record<string, Value>) {
  const original = path.resolve("src/components/markets/shared/desk", file);
  const input = process.env.DESK_STALE_SOURCE_ROOT
    ? path.join(process.env.DESK_STALE_SOURCE_ROOT, file) : original;
  const js = ts.transpileModule(readFileSync(input, "utf8"), {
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
function orderHarness(market = "kr", preview = false, mutation?: (request: Value) => Promise<Value>) {
  const r = runtime();
  const broker = { provider: "ls", profile: "prod", selectionRevision: 0, hydrated: true, providerLabel: "합성", setProvider() {} };
  const auth = { authenticated: true, mode: "prod" };
  const calls: Record<string, Value[]> = { capability: [], buyable: [], reference: [], calendar: [], preview: [], clear: [] as Value[] };
  const read = (kind: string) => (...args: Value[]) => {
    const response = deferred(); calls[kind].push({ args, ...response }); return response.promise;
  };
  const forbidden = () => { throw new Error("order API must not be called"); };
  const props: Value = { market, code: market === "kr" ? "005930" : "AAPL", name: "합성 종목", session: market === "kr" ? "UN" : "regular", exchange: "NAS", lastPrice: 100, enabled: true, onRefresh() {}, account: { accountNo: "fixture-account-a", productCode: "fixture" } };
  const loaded = load("DeskTradePanel.tsx", r, {
    "@/hooks/useLiveOrders": { useLiveOrders: () => ({ enabled: true, message: null }) },
    "@/hooks": { useAuth: () => auth, useExecutionBroker: () => broker },
    "@/lib/api/order-resolution": { getOrderCapability: read("capability"), previewOrder: preview ? read("preview") : forbidden },
    "@/lib/api/orders": { cancelOrder: mutation ?? forbidden, executeOrder: mutation ?? forbidden, modifyOrder: mutation ?? forbidden, getOrderBuyable: read("buyable"), clearAccountCache: async () => { calls.clear.push(true); return { status: "success" }; } },
    "@/lib/api/overseas-market": {
      getOverseasSearchInfo: read("reference"), getOverseasHolidayCalendar: read("calendar"),
      getOverseasBrokerCapabilities: async () => ({ overseas: true, reservation: true, policy: { enabled: true } }),
    },
    "@/lib/order-confirmation": { resetOrderConfirmation() {}, orderConfirmationRevision: () => 0, canSkipOrderConfirmation: () => false },
  });
  const hook = loaded.useDeskOrderController;
  const capability = (call: Value, extra = {}) => ({
    broker: call.args[3].headers["X-Execution-Broker"], profile: call.args[3].headers["X-Execution-Profile"],
    supported_order_types: ["limit", "market"], stock_code: call.args[1], action: call.args[2], routing_mode: "explicit_exchange", allowed_venues: ["KRX", "NXT"], default_venue: "KRX",
    broker_capabilities: { routing_mode: "explicit_exchange", requires_account_auth: true, overseas_reference: true }, ...extra,
  });
  r.mount(() => hook(props));
  return { r, broker, auth, calls, props, capability, Panel: loaded.DeskTradePanel };
}
async function readyOrder(market = "kr") {
  const h = orderHarness(market);
  await h.r.settle();
  h.calls.capability.at(-1).resolve(h.capability(h.calls.capability.at(-1)));
  await h.r.settle();
  h.calls.buyable.at(-1).resolve(market === "kr" ? { status: "success", data: { amount: 1000, quantity: 10 } } : { status: "success", data: { amount: 1000, quantity: 10 } });
  await h.r.settle();
  return h;
}

test("FLICKER: KR/US price refresh keeps display only; account switch and late replies cannot reuse it", async () => {
  for (const market of ["kr", "us"]) {
    const h = await readyOrder(market);
    h.props.lastPrice = 101;
    let c = await h.r.settle();
    assert.equal(c.displayBuyable?.quantity, 10);
    assert.equal(c.maxQuantity, 0); // Previous price is never an order/ratio bound.
    assert.equal(c.state.buyableLoading, true);
    c.applyRatio(1);
    assert.equal(h.r.render().state.quantity, "1");
    const html = renderToStaticMarkup(createElement(h.Panel, {presentation: KR_PRESENTATION, controller: c}));
    assert.match(html, /주문 가능<\/span><span[^>]*>10주/);
    assert.doesNotMatch(html, /계산 중|매수 가능 수량 확인 중/);
    h.calls.buyable.at(-1).reject(new Error("fixture failure"));
    c = await h.r.settle();
    assert.equal(c.displayBuyable?.quantity, 10);
    assert.equal(c.maxQuantity, 0);
    assert.ok(c.state.buyableError);
    c.retryBuyable(); await h.r.settle();
    const old = h.calls.buyable.at(-1);
    h.props.account = {...h.props.account, accountNo: "fixture-account-b"};
    assert.equal(h.r.render().displayBuyable, null);
    await h.r.settle();
    old.resolve(market === "kr" ? {status:"success",data:{amount:9000,quantity:99}} : {status:"success",data:{amount:9000,quantity:99}});
    c = await h.r.settle();
    assert.equal(c.displayBuyable, null);
    h.calls.buyable.at(-1).resolve(market === "kr" ? {status:"success",data:{amount:200,quantity:2,quantity_state:"estimated"}} : {status:"success",data:{amount:200,quantity:2,quantity_state:"estimated"}});
    c = await h.r.settle();
    assert.equal(c.displayBuyable.quantity, 2);
    assert.equal(c.maxQuantity, 2);
    if (market === "kr") {
      h.props.lastPrice = 102;
      c = await h.r.settle();
      assert.equal(c.maxQuantity, 0);
      assert.match(renderToStaticMarkup(createElement(h.Panel, {presentation: KR_PRESENTATION, controller: c})), /계산한 수량 · 주문 가능 여부는 증권사에서 확인/);
    }
  }
});

test("5: policy is withdrawn on side/broker/profile changes; late old response cannot drive venue/validation", async () => {
  const h = await readyOrder();
  assert.ok(h.r.render().state.orderCapability);
  h.r.render().setSide("SELL");
  assert.equal(h.r.render().state.orderCapability, null);
  await h.r.settle();
  const old = h.calls.capability.at(-1);
  h.broker.provider = "kis"; h.broker.profile = "fixture-profile"; h.broker.selectionRevision++;
  assert.equal(h.r.render().brokerCapabilities, undefined);
  await h.r.settle();
  old.resolve(h.capability(old, { block_reason: "OLD BLOCK" }));
  await h.r.settle();
  assert.equal(h.r.render().state.orderCapability, null);
  const next = h.calls.capability.at(-1);
  next.resolve(h.capability(next, { allowed_venues: ["KRX"], block_reason: "NEW BLOCK" }));
  const current = await h.r.settle();
  assert.deepEqual(current.state.orderCapability.allowed_venues, ["KRX"]);
  assert.equal(current.submitDisabledReason, "NEW BLOCK");
});

test("6: deferred price/account changes remove old max/ratio/validation until the matching buyable arrives", async () => {
  const h = await readyOrder();
  h.r.render().setQuantity("20");
  assert.equal(h.r.render().submitDisabledReason, "매수 가능 수량을 초과했습니다");
  h.r.defer(true); h.r.render().setPrice("200");
  let current = h.r.render();
  assert.equal(current.maxQuantity, 0); assert.equal(current.state.buyableLoading, true);
  assert.equal(current.submitDisabledReason, "매수 가능 수량 확인 중");
  current.applyRatio(1);
  assert.equal(h.r.render().state.quantity, "20");
  // The global listener still holds the previous render's callback until cleanup.
  h.r.key("3"); assert.equal(h.r.render().state.quantity, "20");
  await h.r.settle(); h.r.key("3"); assert.equal(h.r.render().state.quantity, "20");
  h.r.defer(false); await h.r.settle();
  const old = h.calls.buyable.at(-1);
  h.props.account = { accountNo: "fixture-account-b", productCode: "fixture" };
  assert.equal(h.r.render().maxQuantity, 0);
  await h.r.settle();
  old.resolve({ status: "success", data: { amount: 9999, quantity: 99 } });
  await h.r.settle(); assert.equal(h.r.render().maxQuantity, 0);
  h.calls.buyable.at(-1).resolve({ status: "success", data: { amount: 400, quantity: 2 } });
  current = await h.r.settle();
  assert.equal(current.maxQuantity, 2); assert.equal(current.state.buyableLoading, false);
  current.applyRatio(1); assert.equal(h.r.render().state.quantity, "2");
});

test("L43: 종목·세션 전환 첫 프레임은 이전 가격을 입력칸·매수 가능 조회에 쓰지 않는다", async () => {
  const h = await readyOrder();
  const settleCapability = async () => {
    h.calls.capability.at(-1).resolve(h.capability(h.calls.capability.at(-1)));
    return h.r.settle();
  };
  // 000660 · 통합(UN) · 1,190,000 실측가 상태로 만든다.
  h.props.code = "000660"; h.props.lastPrice = 1_190_000;
  await h.r.settle();
  let current = await settleCapability();
  assert.equal(current.state.price, "1190000");
  assert.ok(h.calls.buyable.some(call => call.args[0].stockCode === "000660" && call.args[0].price === 1190000));

  // (a) 009150 은 시세 미수신 — 전환 첫 렌더 프레임부터 빈칸이어야 한다.
  h.props.code = "009150"; h.props.lastPrice = null;
  const firstFrame = h.r.render();
  assert.equal(firstFrame.state.price, "");
  h.r.flush();
  assert.deepEqual(
    h.calls.buyable.filter(call => call.args[0].stockCode === "009150" && call.args[0].price === 1190000),
    [],
    "전환 첫 프레임에 이전 종목 가격으로 매수 가능을 조회하지 않는다",
  );
  current = await settleCapability();
  assert.equal(current.state.price, "");
  assert.equal(h.calls.buyable.filter(call => call.args[0].stockCode === "009150").length, 0, "시세 미수신 종목은 가격이 없어 조회하지 않는다");

  // (b) 000660 통합(UN)에서 수동 입력한 가격은 정규장(J) 전환에 남지 않는다.
  h.props.code = "000660"; h.props.session = "UN"; h.props.lastPrice = 1_190_000;
  await h.r.settle();
  current = await settleCapability();
  assert.equal(current.state.price, "1190000");
  h.r.render().setPrice("1180000");
  current = await h.r.settle();
  assert.equal(current.state.price, "1180000");
  assert.ok(h.calls.buyable.some(call => call.args[0].stockCode === "000660" && call.args[0].price === 1180000), "수동 입력 가격으로 조회한 사실을 먼저 확인");
  const marked = h.calls.buyable.length;
  h.props.session = "J"; h.props.lastPrice = null;
  const firstSessionFrame = h.r.render();
  assert.equal(firstSessionFrame.state.price, "");
  h.r.flush();
  assert.deepEqual(
    h.calls.buyable.slice(marked).filter(call => call.args[0].price === 1180000),
    [],
    "세션 전환 첫 프레임에 이전 세션 가격으로 매수 가능을 조회하지 않는다",
  );
  current = await settleCapability();
  assert.equal(current.state.price, "");
  assert.equal(h.calls.buyable.slice(marked).filter(call => call.args[0].stockCode === "000660").length, 0);
});

test("7: US reference notes are scoped to exchange and execution account, including late replies", async () => {
  const h = await readyOrder("us");
  h.calls.reference.at(-1).resolve({ info: {}, message: "OLD NOTE" });
  h.calls.calendar.at(-1).resolve({ supported: false });
  await h.r.settle(); assert.equal(h.r.render().state.usReference.note, "OLD NOTE");
  h.props.exchange = "NYS";
  assert.equal(h.r.render().state.usReference, null);
  await h.r.settle();
  // 거래소가 주문 대상 문맥에 들어가 capability 를 새로 확인한다.
  h.calls.capability.at(-1).resolve(h.capability(h.calls.capability.at(-1)));
  await h.r.settle();
  const oldInfo = h.calls.reference.at(-1), oldCalendar = h.calls.calendar.at(-1);
  h.props.exchange = "AMS"; await h.r.settle();
  h.calls.capability.at(-1).resolve(h.capability(h.calls.capability.at(-1)));
  await h.r.settle();
  oldInfo.resolve({ info: {}, message: "LATE OLD NOTE" }); oldCalendar.resolve({ supported: false });
  await h.r.settle(); assert.equal(h.r.render().state.usReference, null);
  h.calls.reference.at(-1).resolve({ info: {}, message: "NEW NOTE" });
  h.calls.calendar.at(-1).resolve({ supported: false });
  await h.r.settle(); assert.equal(h.r.render().state.usReference.note, "NEW NOTE");
  h.broker.selectionRevision++;
  assert.equal(h.r.render().state.usReference, null);
});

function liveHarness(market = "kr", fetchFeedStatus = () => { throw new Error("unexpected request"); }) {
  const r = runtime();
  const { hook, ...fixture } = liveFixture(r, market, fetchFeedStatus);
  r.mount(() => hook(fixture.props));
  return { r, ...fixture };
}

function liveFixture(r: ReturnType<typeof runtime>, market: string, fetchFeedStatus: () => never) {
  const broker = { provider: "ls", profile: "prod", selectionRevision: 0, hydrated: true };
  const calls: Record<string, Value[]> = {};
  const adapter: Value = { market, rules: market === "kr" ? KR_RULES : US_RULES, intervals: {}, normalizeCode: (s: string) => s };
  for (const name of ["Account", "Orders", "Candles", "Technical", "Flow", "Orderbook"]) {
    calls[name] = [];
    adapter[`fetch${name}`] = (ctx: Value) => { const response = deferred(); calls[name].push({ ctx, ...response }); return response.promise; };
  }
  const props = { market, code: market === "kr" ? "005930" : "AAPL", session: market === "kr" ? "J" : "regular", usAuthority: undefined as Value, timeframe: "D", enabled: true, tab: "chart", entryVisible: true, viewportMode: "desktop" };
  const streamHandlers: Value = {};
  const hook = load("live/useDeskLiveData.ts", r, {
    "@/hooks": { useAuth: () => ({ authenticated: true, mode: "prod", hts_id: "fixture" }), useExecutionBroker: () => broker },
    "./registry": { deskLiveAdapterFor: () => adapter },
    "./useQuoteOnlyStream": { quoteLookupErrorFor, useQuoteOnlyStream: (options: Value) => { Object.assign(streamHandlers, options); return { byCode: {}, lastFrameAt: 0, error: null, errorCodes: [] }; } },
    "./request-timeout": { DESK_HTTP_TIMEOUT_MS, US_CHART_HTTP_TIMEOUT_MS, deskDomainTimeoutMs, withDeskRequestTimeout: (signal: Value, read: Value) => read(signal) },
    "@/lib/api/market": { MINUTE_CANDLES_DEEP_LIMIT: 20000, fetchRealtimeFeedStatus: fetchFeedStatus },
  }).useDeskLiveData;
  return { hook, calls, props, broker, adapter, streamHandlers };
}
test("W83: live hook closes inactive US streams and opens once per authority session", async () => {
  const h = liveHarness("us");
  const transitions: string[] = [];
  h.adapter.openOrderbookStream = (ctx: Value) => {
    transitions.push(`open:${ctx.session}:${ctx.usAuthority?.state}`);
    return () => transitions.push(`close:${ctx.session}`);
  };
  const render = (session: string, state?: string) => {
    h.props.session = session;
    h.props.usAuthority = state ? { state, active_session: state === "open" ? session : null } : undefined;
    h.r.render();
    h.r.flush(true);
    h.r.flush(false);
  };
  render("");
  assert.deepEqual(transitions, []);
  render("after", "open");
  assert.deepEqual(transitions.splice(0), ["open:after:open"]);
  render("after", "closed");
  assert.deepEqual(transitions.splice(0), ["close:after"]);
  render("regular", "open");
  render("after", "open");
  assert.deepEqual(transitions.splice(0), ["open:regular:open", "close:regular", "open:after:open"]);
  render("after", "unknown");
  assert.deepEqual(transitions, ["close:after"]);
  assert.ok(h.calls.Orderbook.length > 0);
});

test("W83: an inactive US orderbook still reads REST and does not probe feed status", async () => {
  for (const state of [undefined, "closed", "unknown", "unavailable"]) {
    let probes = 0;
    const h = liveHarness("us", () => { probes++; throw new Error("fixture disconnected"); });
    h.props.session = "";
    h.props.usAuthority = state ? { state, active_session: null } : undefined;
    h.adapter.openOrderbookStream = () => () => {};
    await h.r.settle();
    for (const [id, timer] of [...h.r.timers]) {
      if (h.r.timerDelays.get(id) === 12_000) timer();
    }
    const current = await h.r.settle();
    assert.equal(probes, 0, state);
    assert.equal(current.live.bookPipeNote, null);
    assert.equal(current.live.bookPipeAlive, false);
    assert.equal(current.live.bookFrameSeen, false);
    assert.equal(current.status.orderbook.error, undefined);
    assert.equal(h.calls.Orderbook.at(-1).ctx.session, "");
  }
});

const bars = (close: number) => [{ time: 1, open: close, high: close, low: close, close, volume: 1 }];

test("9: old candles and indicators disappear before period effects; late reply ignored, new period recovers", async () => {
  const h = liveHarness(); await h.r.settle();
  h.calls.Candles.at(-1).resolve({ overlay: { candles: bars(100), officialCandles: bars(100), indicators: { ma5: [100] }, rsSeries: [100], candleAxis: "J" } });
  await h.r.settle(); assert.equal(h.r.render().overlay.candles[0].close, 100);
  h.props.timeframe = "W";
  let current = h.r.render(); assert.equal(current.overlay.candles, undefined); assert.equal(current.overlay.indicators, undefined);
  assert.equal(current.overlay.officialCandles, undefined); assert.equal(current.status.candles.origin, "sample");
  await h.r.settle(); const old = h.calls.Candles.at(-1);
  h.props.timeframe = "1m";
  // Deliberately resolve before cleanup to exercise the response context fence.
  h.r.render(); old.resolve({ overlay: { candles: bars(999) } }); await Promise.resolve();
  assert.equal(h.r.render().overlay.candles, undefined);
  await h.r.settle(); h.calls.Candles.at(-1).resolve({ overlay: { candles: bars(3), candleAxis: "J" } });
  current = await h.r.settle(); assert.equal(current.overlay.candles[0].close, 3);
});

test("10: account, holdings and orders clear on broker/profile changes and restart immediately; old replies ignored", async () => {
  const h = liveHarness(); await h.r.settle();
  h.calls.Account.at(-1).resolve({ overlay: { account: { cash: 100 }, holdings: [{ qty: 10 }], myPosition: { qty: 10 } } });
  h.calls.Orders.at(-1).resolve({ overlay: { orders: [{ orderNo: "old" }], orderMeta: {}, orderHistory: { phase: "live" } } });
  await h.r.settle(); assert.equal(h.r.render().overlay.myPosition.qty, 10);
  h.broker.provider = "kis"; h.broker.selectionRevision++;
  const cleared = h.r.render();
  for (const field of ["account", "holdings", "myPosition", "orders", "orderMeta", "orderHistory"]) assert.equal(cleared.overlay[field], undefined, field);
  await h.r.settle(); assert.equal(h.calls.Account.length, 2); assert.equal(h.calls.Orders.length, 2);
  const oldAccount = h.calls.Account.at(-1), oldOrders = h.calls.Orders.at(-1);
  h.broker.profile = "fixture-next"; h.r.render();
  oldAccount.resolve({ overlay: { account: { cash: 999 } } }); oldOrders.resolve({ overlay: { orders: [{ orderNo: "late" }] } });
  await Promise.resolve(); assert.equal(h.r.render().overlay.account, undefined);
  await h.r.settle();
  h.calls.Account.at(-1).resolve({ overlay: { account: { cash: 20 }, myPosition: { qty: 2 } } });
  h.calls.Orders.at(-1).resolve({ overlay: { orders: [{ orderNo: "new" }] } });
  const current = await h.r.settle(); assert.equal(current.overlay.account.cash, 20); assert.equal(current.overlay.orders[0].orderNo, "new");
});

test("additional: KR axis clears candles/technical/flow/book; US all-session minute history survives a session change", async () => {
  const h = liveHarness(); h.props.tab = "flow"; await h.r.settle();
  h.calls.Candles.at(-1).resolve({ overlay: { candles: bars(100) } });
  h.calls.Technical.at(-1).resolve({ overlay: { technical: { marker: "J" } } });
  h.calls.Flow.at(-1).resolve({ overlay: { flow: { marker: "J" } } });
  h.calls.Orderbook.at(-1).resolve({ overlay: { asks: [{ price: 100, qty: 10 }], bids: [] } });
  await h.r.settle(); h.props.session = "NX";
  const cleared = h.r.render();
  for (const field of ["candles", "technical", "flow", "asks", "bids"]) assert.equal(cleared.overlay[field], undefined, field);
  await h.r.settle();
  h.calls.Candles.at(-1).resolve({ overlay: { candles: bars(200) } });
  h.calls.Technical.at(-1).resolve({ overlay: { technical: { marker: "NX" } } });
  h.calls.Flow.at(-1).resolve({ overlay: { flow: { marker: "NX" } } });
  h.calls.Orderbook.at(-1).resolve({ overlay: { asks: [{ price: 200, qty: 2 }], bids: [] } });
  const current = await h.r.settle();
  assert.equal(current.overlay.candles[0].close, 200); assert.equal(current.overlay.technical.marker, "NX");
  assert.equal(current.overlay.flow.marker, "NX"); assert.equal(current.overlay.asks[0].price, 200);
  const us = liveHarness("us"); us.props.timeframe = "1m"; await us.r.settle();
  us.calls.Candles.at(-1).resolve({ overlay: { candles: bars(300) } }); await us.r.settle();
  us.props.session = "after"; assert.equal(us.r.render().overlay.candles[0].close, 300);
});

function controllerHarness(market = "us", watchlist = [{ code: "AAPL", exchange: "NAS" }, { code: "IBM", exchange: "NYS" }, { code: "SPY", exchange: "AMS" }], initialCode = "") {
  const r = runtime(), requests: Value[] = [];
  const data = {
    overlay: { watchlist },
    entry: { quote: "pending" },
    status: buildEmptyDeskLiveStatus(), live: { byCode: {}, sparkByCode: {}, sparkTimesByCode: {} },
  };
  const hook = load("useDeskController.ts", r, {
    "./live/registry": { deskLiveAdapterFor: () => ({ rules: market === "kr" ? KR_RULES : US_RULES, intervals:{candles:US_CHART_CHECK_DEFAULT_MS} }) },
    "@/lib/api/session-authority": {
      SessionAuthorityLifetime: class {
        current = { state: "unavailable", reason: "fixture" } as Value;
        reset() {} value() { return this.current; }
        orderValue() { return { state: "unavailable", reason: "fixture" }; }
        refresh(exchange: string) { const response = deferred(); requests.push({ exchange, ...response }); return response.promise.then(next => this.current = next); }
      }, sessionAuthorityRefreshDue: () => false,
    },
    // The live feed answers the product-info probe for whatever code is selected (a listed stock),
    // so the order panel is not held in the 「상품군 확인 중」 lock these watchlist scenarios do not test.
    "./live": { DESK_LIVE_DOMAIN_LABELS: {}, useDeskLiveData: ({ code }: { code: string }) => {
      const cached = (data.overlay as Value).stockInfo?.productInfo;
      if (!cached || cached.symbol !== code) (data.overlay as Value).stockInfo = { facts: [], financials: [], filings: [], reports: [], productInfo: { market, symbol: code, productType: "stock" } };
      return data;
    } },
    "./DeskTradePanel": { useDeskOrderController: (props: Value) => props },
  }).useDeskController;
  r.mount(() => hook(market, { initialCode }));
  const result = (exchange: string) => ({ state: "available", expiresMono: 999, authority: { exchange, state: "open", active_session: "regular", as_of: 1, authority_generation: exchange } });
  return { r, requests, result, data };
}

// 보완-1: useDeskController 의 상품군 잠금 배선(orderUnsupported·orderProductPending·orderProductError)을 지킨다.
function lockHarness(initialCode: string) {
  const r = runtime();
  const data: Value = {
    overlay: { watchlist: [{ code: initialCode }] },
    entry: { quote: "pending" },
    status: buildEmptyDeskLiveStatus(), live: { byCode: {}, sparkByCode: {}, sparkTimesByCode: {} },
    productProbeError: null, retryProductInfo() {},
  };
  const retry = () => {};
  data.retryProductInfo = retry;
  const hook = load("useDeskController.ts", r, {
    "./live/registry": { deskLiveAdapterFor: () => ({ rules: KR_RULES, intervals: { candles: US_CHART_CHECK_DEFAULT_MS } }) },
    "./live": { DESK_LIVE_DOMAIN_LABELS: {}, useDeskLiveData: () => data },
    "./DeskTradePanel": { useDeskOrderController: (props: Value) => props },
  }).useDeskController;
  r.mount(() => hook("kr", { initialCode }));
  const answer = (productInfo: Value) => { data.overlay.stockInfo = { facts: [], financials: [], filings: [], reports: [], productInfo }; };
  return { r, data, retry, answer };
}

test("보완-1: 상품군 판정 전·ELW 응답·주식 응답·다른 종목 응답·실패 노출이 컨트롤러 잠금 배선을 지난다", async () => {
  const h = lockHarness("57JBHH");
  const frames: Value[] = [];
  const snap = () => { const o = h.r.render().orderController; frames.push({ u: o.orderUnsupported, p: o.orderProductPending }); return o; };

  // (a) 응답 전 첫 렌더: 잠금(확인 중), 조회 전용 아님.
  let o = snap();
  assert.equal(o.orderProductPending, true);
  assert.equal(o.orderUnsupported, false);

  // (d) 다른 종목 응답은 현재 종목 잠금을 풀지 못한다.
  h.answer({ market: "kr", symbol: "005930", productType: "stock", orderSupported: true });
  o = snap();
  assert.equal(o.orderProductPending, true);
  assert.equal(o.orderUnsupported, false);

  // (e) 프로브 실패: 잠금 유지 + 오류·재시도 전달.
  h.data.productProbeError = "상품군 확인 실패";
  o = snap();
  assert.equal(o.orderProductPending, true);
  assert.equal(o.orderProductError, "상품군 확인 실패");
  assert.equal(o.onRetryProductCheck, h.retry);

  // (b) 일치하는 ELW 응답: 같은 프레임에서 조회 전용으로 바뀌고 pending 은 해제, 오류는 null.
  h.answer({ market: "kr", symbol: "57JBHH", productType: "elw", orderSupported: false });
  o = snap();
  assert.equal(o.orderUnsupported, true);
  assert.equal(o.orderProductPending, false);
  assert.equal(o.orderProductError, null);
  // 둘 다 false 인 중간 프레임이 한 번도 없었다.
  assert.equal(frames.filter(f => !f.u && !f.p).length, 0);
});

test("보완-1 (c): 일치하는 주식 응답이면 조회 전용도 확인 중도 아니다", async () => {
  const h = lockHarness("005930");
  assert.equal(h.r.render().orderController.orderProductPending, true);
  h.answer({ market: "kr", symbol: "005930", productType: "stock", orderSupported: true });
  const o = h.r.render().orderController;
  assert.equal(o.orderUnsupported, false);
  assert.equal(o.orderProductPending, false);
});

test("W83: controller consumers get the authoritative session on the first render", async () => {
  const h = controllerHarness();
  await h.r.settle();
  assert.equal(h.r.render().session, "");
  const regular = h.result("NAS");
  h.requests.at(-1).resolve(regular);
  // Resolve the authority request without running any controller effects.
  await Promise.resolve();
  await Promise.resolve();
  assert.equal(h.r.render().session, "regular");
  assert.equal(h.r.render().orderController.session, "regular");
});

test("W83 expiry: pending refresh retains only valid published authority", async (t) => {
  const { cases } = JSON.parse(readFileSync("../../contracts/fixtures/session-authority-v1/wire.json", "utf8")) as {
    cases: { id: string; response: SessionAuthority }[];
  };
  const regular = { ...cases.find(({ id }) => id === "open")!.response, server_remaining_ms: 30_000 };
  const after = {
    ...regular, active_session: "after", as_of: regular.as_of + 31, valid_until: regular.valid_until + 31,
    authority_generation: "d".repeat(64),
  };
  const expired = { state: "unavailable", reason: "authority_expired" };
  for (const [name, anomaly] of [["expiry", null], ["reversal", 28_000], ["non-finite clock", NaN]] as const) {
    await t.test(name, async (t) => {
      const r = runtime();
      let mono = 0;
      t.mock.method(performance, "now", () => mono);
      const requests: ReturnType<typeof deferred>[] = [];
      const transitions: string[] = [];
      const live = liveFixture(r, "us", () => assert.fail("unexpected fixture feed probe"));
      live.adapter.openOrderbookStream = ({ session }: { session: string }) => {
        transitions.push(`open:${session}`);
        return () => transitions.push(`close:${session}`);
      };
      const observed: { orderAuthority?: Parameters<typeof deskOrderEventPrice>[0]["orderAuthority"] } = {};
      const hook = load("useDeskController.ts", r, {
        "./live/registry": { deskLiveAdapterFor: () => live.adapter },
        "./live": { DESK_LIVE_DOMAIN_LABELS: {}, useDeskLiveData: live.hook },
        "./DeskTradePanel": { useDeskOrderController: (props: Value) => props },
        "./live/order-event-price": { deskOrderEventPrice: (input: Parameters<typeof deskOrderEventPrice>[0]) => {
          observed.orderAuthority = input.orderAuthority;
          return deskOrderEventPrice(input);
        }, sessionAuthorityGatesPrice },
        "@/lib/api/session-authority": {
          receiveDisplaySessionAuthority,
          sessionAuthorityRefreshDue,
          SessionAuthorityLifetime: class extends SessionAuthorityLifetime {
            constructor(...args: ConstructorParameters<typeof SessionAuthorityLifetime>) {
              super(() => mono, () => regular.as_of * 1000 + mono, (exchange) => {
                assert.equal(exchange, "NAS");
                const response = deferred();
                requests.push(response);
                return response.promise;
              }, args[3]);
            }
          },
        },
      }).useDeskController;
      r.mount(() => hook("us")).setSelected("AAPL", "NAS");
      await r.settle();
      assert.equal(requests.length, 1);
      const authorityTick = r.timers.get(1);
      assert.ok(authorityTick);
      requests[0].resolve(regular);
      const initial = await r.settle();
      assert.equal(initial.session, "regular");
      assert.equal(initial.authorityResult.expiresMono, 30_000);
      assert.equal(observed.orderAuthority?.state, "available");
      assert.deepEqual(transitions, ["open:regular"]);

      for (const time of [25_000, 29_000]) {
        mono = time;
        authorityTick();
        assert.equal((await r.settle()).session, "regular");
        assert.equal(observed.orderAuthority?.state, "available");
        assert.equal(requests.length, 2);
        assert.deepEqual(transitions, ["open:regular"]);
      }
      mono = anomaly ?? 31_000;
      authorityTick();
      const withdrawn = await r.settle();
      assert.equal(withdrawn.session, "", `published authority at monotonic time ${mono}`);
      assert.deepEqual(withdrawn.authorityResult, expired);
      assert.deepEqual(observed.orderAuthority, expired);
      assert.deepEqual(transitions, ["open:regular", "close:regular"]);

      mono = 31_000;
      authorityTick();
      assert.equal((await r.settle()).session, "");
      assert.deepEqual(transitions, ["open:regular", "close:regular"]);
      assert.equal(requests.length, 2);
      requests[1].resolve(after);
      assert.equal((await r.settle()).session, "after");
      assert.equal(observed.orderAuthority?.state, "available");
      assert.deepEqual(transitions, ["open:regular", "close:regular", "open:after"]);
    });
  }
});

test("8: exchange transition immediately withdraws authority from consumers, discards old reply, accepts new exchange", async () => {
  const h = controllerHarness(); await h.r.settle();
  h.requests.at(-1).resolve(h.result("NAS")); await h.r.settle(); assert.equal(h.r.render().authority.exchange, "NAS");
  h.r.render().setSelected("IBM"); assert.equal(h.r.render().authority, undefined);
  await h.r.settle(); const old = h.requests.at(-1);
  h.r.render().setSelected("SPY"); await h.r.settle();
  old.resolve(h.result("NYS")); await h.r.settle(); assert.equal(h.r.render().authority, undefined);
  h.requests.at(-1).resolve(h.result("AMS")); const current = await h.r.settle();
  assert.equal(current.authority.exchange, "AMS"); assert.equal(current.liveSessionId, "regular");
});

test("additional: a quote click from the previous symbol is not reapplied to the new order ticket", async () => {
  const h = controllerHarness(); await h.r.settle();
  h.r.render().requestPrefill(123); assert.equal(h.r.render().orderController.prefilledPrice.price, 123);
  h.r.render().setSelected("IBM"); assert.equal(h.r.render().orderController.prefilledPrice, null);
  h.r.render().setSelected("AAPL"); assert.equal(h.r.render().orderController.prefilledPrice, null);
  h.r.render().requestPrefill(456); assert.equal(h.r.render().orderController.prefilledPrice.price, 456);
});

test("additional: amendment uses latest open quantity, including delayed rows; account change clears input", async () => {
  const r = runtime();
  const exported = load("DeskFeaturePanels.tsx", r, {}).DeskOrderActivityPanel;
  const component = exported.type ?? exported;
  const modifications: Value[] = [];
  const props: Value = { presentation: KR_PRESENTATION,
    orders: [{ orderNo: "same-id", openQty: 10, price: 100, qty: 10, status: "접수" }], meta: {},
    onModify: (...args: Value[]) => { modifications.push(args); } };
  const nodes = (node: Value): Value[] => !node || typeof node !== "object" ? []
    : Array.isArray(node) ? node.flatMap(nodes) : [node, ...nodes(node.props?.children)];
  const button = (label: string) => nodes(r.render()).find(node => node.type === "button" && node.props.children === label);
  const quantity = () => nodes(r.render()).find(node => node.props?.label === "정정 수량");
  r.mount(() => component(props));
  button("정정").props.onClick(); assert.equal(quantity().props.value, "10");
  props.orders = [{ ...props.orders[0], openQty: 3 }];
  props.meta = { pendingStatus: { phase: "failed", reason: "미체결 조회 지연 · 확인 중" } };
  assert.equal(button("확인").props.disabled, true);
  await button("확인").props.onClick(); assert.equal(modifications.length, 0);
  quantity().props.onValueChange("3");
  assert.equal(button("확인").props.disabled, true);
  props.meta = { pendingStatus: { phase: "live" } }; props.historyStatus = { phase: "live" };
  assert.equal(button("확인").props.disabled, false);
  await button("확인").props.onClick(); assert.equal(modifications[0][1], 3);
  button("정정").props.onClick();
  props.orders = undefined; r.render();
  props.orders = [{ orderNo: "same-id", openQty: 2, price: 200, qty: 2, status: "접수" }];
  assert.equal(quantity(), undefined);
  button("정정").props.onClick(); assert.equal(quantity().props.value, "2");
});

test("R6 권고3: a stream disconnect reaches onDown (quote status) only — it never becomes the canonical lookup failure", async () => {
  const r = runtime(), downs: string[] = [];
  let onDown: ((error: string) => void) | null = null;
  const hook = load("live/useQuoteOnlyStream.ts", r, {
    // Lookups stay pending: any failure in the store could only come from the disconnect.
    "@/lib/api/market": { getLastKnownPrices: () => deferred().promise },
  }).useQuoteOnlyStream;
  const props = { market: "kr", session: "UN", codes: ["005930"], enabled: true, onDown: (error: string) => downs.push(error),
    openStream: (_ctx: Value, _frames: Value, down: (error: string) => void) => { onDown = down; return () => {}; } };
  r.mount(() => hook(props)); await r.settle();
  onDown!("실시간 연결 끊김"); await r.settle();
  assert.deepEqual(downs, ["실시간 연결 끊김"]);
  assert.equal(r.render().error, null);
  assert.deepEqual(r.render().errorCodes, []);
});

test("RT3: a new KR axis hides the old quote immediately and drops delayed frames and reads", async () => {
  const r = runtime(), requests: Value[] = [], streams: Value[] = [];
  const hook = load("live/useQuoteOnlyStream.ts", r, {
    "@/lib/api/market": { getLastKnownPrices: () => { const request = deferred(); requests.push(request); return request.promise; } },
  }).useQuoteOnlyStream;
  const props = { market: "kr", session: "J", codes: ["005930"], enabled: true,
    openStream: (_ctx: Value, frames: Value) => { streams.push(frames); return () => {}; } };
  r.mount(() => hook(props)); await r.settle();
  const frame = (axis: string, price: number) => ({ code: "005930", axis, price, ts: 1, tradingDate: "2026-10-20" });
  streams.at(-1)([frame("J", 100)], "fixture"); assert.equal(r.render().byCode["005930"].price, 100);
  const old = streams.at(-1), request = requests.at(-1);
  props.session = "NX";
  assert.equal(r.render().byCode["005930"], undefined);
  await r.settle();
  old([frame("NX", 999)], "late");
  request.resolve({ quotes: [{ market: "kr", symbol: "005930", quote_axis: "nxt", price: 999 }] });
  await r.settle();
  assert.equal(r.render().byCode["005930"], undefined);
  streams.at(-1)([frame("NX", 200)], "fixture"); assert.equal(r.render().byCode["005930"].price, 200);
});

// Actual GET wrappers -> KR adapter functions. All transport is synthetic and
// any mutation fails. Reuse the same source override for baseline/mutation runs.
function staleReads() {
  const responses: Record<string, Value> = {
    pending: { status: "success", data: { orders: [] } },
    history: { status: "success", data: { orders: [] } },
    account: { status: "success", data: {
      deposit: { deposit: 0, total_eval: 1000, purchase_amount: 1000, eval_amount: 1000, profit_loss: 0 },
      holdings: [{ stock_code: "005930", stock_name: "합성", quantity: 10, avg_price: 100, current_price: 100, eval_amount: 1000, profit_loss: 0, profit_rate: 0 }],
      holdings_count: 1,
    } },
  };
  const api = load("../../../../lib/api/orders.ts", runtime(), {
    "./client": {
      apiGetSharedExecution: async (url: string) => responses[url.includes("/history") ? "history" : url.split("/").at(-1)!],
      apiPost: () => { throw new Error("mutation forbidden"); },
    },
  });
  const file = path.join(process.env.DESK_STALE_SOURCE_ROOT ?? path.resolve("src/components/markets/shared/desk"), "live/kr.ts");
  const source = ts.createSourceFile(file, readFileSync(file, "utf8"), ts.ScriptTarget.Latest, true);
  const names = ["fetchAccount", "fetchOrders", "orderSide", "historyDeskStatus"];
  const functions = source.statements.filter((node) => ts.isFunctionDeclaration(node) && names.includes(node.name?.text ?? ""));
  assert.equal(functions.length, 4);
  const deps = {
    buildAccountPatch, buildOrdersPatch, mapAccountHoldings, mergeOrderRows, mapDeskOrder, pendingDeskOrderStatus, orderTimeLabel, errorMessage, requireDeskOrderRows,
    ApiError, normalizeDomesticOrderCode, normalizeDomesticStockCode, executionBrokerLabel, normalizeExecutionBrokerProvider,
    getOrdersAccount: api.getOrdersAccount, getPendingOrders: api.getPendingOrders, getOrderHistory: api.getOrderHistory,
    getAccountInfo: async () => ({ data: { account_no_full: "fixture", provider: "ls" } }),
    getStoredExecutionBroker: () => "ls", currentSeoulDateDigits: () => "20261020", nowTimeLabel: () => "10:00:00",
  };
  const sharedSource = ts.createSourceFile("domain-factories.ts", readFileSync(path.join(path.dirname(file), "domain-factories.ts"), "utf8"), ts.ScriptTarget.Latest, true);
  const sharedNames = ["fetchAccountSources", "fetchDeskAccount", "fetchDeskOrders"];
  const sharedFunctions = sharedSource.statements.filter(n => ts.isFunctionDeclaration(n) && sharedNames.includes(n.name?.text ?? ""));
  assert.equal(sharedFunctions.length, sharedNames.length);
  const js = ts.transpileModule([...sharedFunctions.map(n => n.getText(sharedSource).replace(/^export\s+/, "")), ...functions.map(n => n.getText(source))].join("\n"), { compilerOptions: { target: ts.ScriptTarget.ES2022 } }).outputText;
  const reads = new Function(...Object.keys(deps), `${js}; return { fetchAccount, fetchOrders };`)(...Object.values(deps));
  return { responses, api, account: () => reads.fetchAccount({ code: "005930" }), orders: () => reads.fetchOrders({}) };
}

test("F1-1: stale pending/history cannot render synchronized zero; fresh empty recovers", async () => {
  const h = staleReads();
  const Panel = load("DeskFeaturePanels.tsx", runtime(), {}).DeskOrderActivityPanel;
  const html = (patch: Value, status: Value = { phase: "live" }) => renderToStaticMarkup(createElement(Panel, {
    presentation: KR_PRESENTATION, orders: patch.overlay.orders, meta: patch.overlay.orderMeta,
    historyStatus: patch.overlay.orderHistory, status,
  }));
  h.responses.pending = { ...h.responses.pending, stale: true, stale_reason: "fixture delay" };
  let patch = await h.orders();
  let rendered = html(patch);
  assert.match(rendered, /미체결 조회 지연.*확인 중/);
  assert.doesNotMatch(rendered.split("최근 주문/체결 내역")[0], /0건|미체결 주문이 없습니다|10:00:00 동기화/);
  h.responses.pending.stale = false; h.responses.history.stale = true;
  patch = await h.orders(); rendered = html(patch);
  assert.match(rendered, /이력 조회 지연.*확인 중/);
  assert.doesNotMatch(rendered.split("최근 주문/체결 내역")[1], /0건/);
  h.responses.history.stale = false;
  patch = await h.orders(); rendered = html(patch);
  assert.match(rendered, /0건/); assert.match(rendered, /미체결 주문이 없습니다/);
  assert.match(rendered, /10:00:00 동기화/);
  // A later total polling failure must override the retained successful meta.
  rendered = html(patch, { phase: "failed", reason: "양쪽 조회 지연" });
  assert.doesNotMatch(rendered, /0건|미체결 주문이 없습니다|10:00:00 동기화/);
  const live = liveHarness(); live.broker.provider = "kis"; live.adapter.intervals.orders = 1000;
  let notice!: (value: Value) => void;
  live.adapter.openNoticeStream = (_ctx: Value, callback: typeof notice) => { notice = callback; return () => {}; };
  await live.r.settle();
  live.calls.Orders.at(-1).resolve(patch); await live.r.settle();
  for (const tick of live.r.timers.values()) tick();
  await live.r.settle();
  live.calls.Orders.at(-1).reject(new Error("양쪽 조회 지연"));
  await live.r.settle();
  notice({ orderNo: "fixture", code: "005930", name: "합성", side: "매수",
    fillQty: 1, fillPrice: 100, fillTime: "10:00:01", orderQty: 1, isFill: true, isRejected: false, isAccepted: false });
  const afterNotice = await live.r.settle();
  assert.equal(afterNotice.status.orders.origin, "live");
  rendered = html({ overlay: afterNotice.overlay });
  assert.doesNotMatch(rendered, /0건|미체결 주문이 없습니다|10:00:00 동기화/);
  assert.match(rendered, /조회 지연/);
});

test("F2 A / F1-2: stale first account preserves 10-share sell; missing account blocks 100 shares", async () => {
  const reads = staleReads();
  reads.responses.account.stale = true;
  reads.responses.account.stale_reason = "fixture delay";
  const patch = await reads.account();
  assert.equal(patch.overlay.myPosition.qty, 10);
  assert.equal(patch.overlay.account.stale, true);
  const AccountPanel = load("DeskAccountPanel.tsx", runtime(), {}).DeskAccountPanel;
  assert.match(renderToStaticMarkup(createElement(AccountPanel, {
    presentation: KR_PRESENTATION, account: patch.overlay.account, holdings: patch.overlay.holdings,
  })), /계좌 조회 지연 · 이전 조회 자료/);
  const h = await readyOrder();
  h.props.account = patch.overlay.account; h.props.position = patch.overlay.myPosition;
  h.r.render().setDryRun(true);
  h.r.render().setSide("SELL"); h.r.render().setQuantity("5");
  await h.r.settle();
  h.calls.capability.at(-1).resolve(h.capability(h.calls.capability.at(-1)));
  let current = await h.r.settle();
  assert.equal(current.submitDisabledReason, null);
  assert.equal(current.quantityPending, true);
  current.applyRatio(1); h.r.key("3");
  assert.equal(h.r.render().state.quantity, "10");
  const ticket = renderToStaticMarkup(createElement(h.Panel, { presentation: KR_PRESENTATION, controller: current, availableCash: 0 }));
  assert.match(ticket, /보유 수량 확인 중/);
  assert.match(ticket, /계좌 현금<\/span><span[^>]*>확인 중/);
  assert.doesNotMatch(ticket.match(/<button[^>]*>주문 점검<\/button>/)?.[0] ?? "disabled", /disabled/);
  // Recovery restores the real bounds and shortcuts.
  reads.responses.account.stale = false;
  const fresh = await reads.account();
  h.props.account = fresh.overlay.account; h.props.position = fresh.overlay.myPosition;
  current = h.r.render(); assert.equal(current.maxQuantity, 10);
  current.applyRatio(1); assert.equal(h.r.render().state.quantity, "10");
  h.r.render().setQuantity("11"); assert.equal(h.r.render().submitDisabledReason, "실제 보유 수량을 초과했습니다");
  reads.responses.account.data.holdings = [];
  const empty = await reads.account();
  h.props.account = empty.overlay.account; h.props.position = empty.overlay.myPosition;
  assert.equal(h.r.render().submitDisabledReason, "매도 가능한 실제 보유 수량이 없습니다");
  h.props.account = undefined; h.props.position = undefined;
  h.r.render().setQuantity("100");
  assert.equal(h.r.render().submitDisabledReason, "보유 수량 확인 중");
  assert.equal(h.r.render().quantityPending, true);
  reads.responses.account = { status: "success" };
  await assert.rejects(reads.account(), /계좌 조회 응답이 비어/);
  // A later failed account poll marks the preserved snapshot as delayed.
  const live = liveHarness(); live.adapter.intervals.account = 1000; await live.r.settle();
  live.calls.Account.at(-1).resolve(fresh); await live.r.settle();
  for (const tick of live.r.timers.values()) tick();
  await live.r.settle();
  live.calls.Account.at(-1).reject(new Error("fixture account failure"));
  const failed = await live.r.settle();
  assert.equal(failed.overlay.account.stale, true);
  assert.equal(failed.overlay.myPosition.stale, true);
});

test("F2 buy bounds: missing blocks, stale keeps last limit and pending label, fresh recovers", async () => {
  const h = await readyOrder();
  h.r.render().setDryRun(true);
  h.r.render().setQuantity("5"); h.r.render().setPrice("200");
  await h.r.settle();
  assert.equal(h.r.render().submitDisabledReason, "매수 가능 수량 확인 중");
  h.calls.buyable.at(-1).reject(new Error("fixture read failure"));
  await h.r.settle();
  assert.equal(h.r.render().submitDisabledReason, "매수 가능 수량 확인 중");
  h.r.render().setPrice("210"); await h.r.settle();
  h.calls.buyable.at(-1).resolve({ status: "success", stale: true, stale_reason: "fixture delay", data: { amount: 630, quantity: 3 } });
  let current = await h.r.settle();
  assert.equal(current.maxQuantity, 3);
  assert.equal(current.quantityPending, true);
  assert.match(current.state.buyableError, /매수 가능 조회 지연/);
  assert.equal(current.submitDisabledReason, "매수 가능 수량을 초과했습니다");
  current.applyRatio(0.5); assert.equal(h.r.render().state.quantity, "1");
  h.r.key("3"); assert.equal(h.r.render().state.quantity, "3");
  assert.equal(h.r.render().submitDisabledReason, null);
  const rendered = renderToStaticMarkup(createElement(h.Panel, { presentation: KR_PRESENTATION, controller: current }));
  assert.match(rendered, /주문 가능<\/span><span[^>]*>확인 중 · 마지막 확인 3주/);
  h.r.render().setPrice("220"); await h.r.settle();
  h.calls.buyable.at(-1).resolve({ status: "success", stale: true, data: { amount: 0, quantity: 0 } });
  current = await h.r.settle();
  assert.equal(current.maxQuantity, 0); assert.equal(current.quantityPending, true);
  assert.equal(current.submitDisabledReason, "매수 가능 수량을 초과했습니다");
  current.applyRatio(1); assert.equal(h.r.render().state.quantity, "3");
  h.r.render().setPrice("300"); await h.r.settle();
  h.calls.buyable.at(-1).resolve({ status: "success", data: { amount: 600, quantity: 2 } });
  current = await h.r.settle();
  assert.equal(current.quantityPending, false); assert.equal(current.maxQuantity, 2);
  assert.equal(current.submitDisabledReason, "매수 가능 수량을 초과했습니다");
  current.applyRatio(1); assert.equal(h.r.render().state.quantity, "2");
});

test("F2 B: stale 10 held / 3 orderable caps sell validation and ratio shortcuts at 3", async () => {
  const h = await readyOrder();
  h.props.account.stale = true;
  h.props.position = { qty: 10, orderableQty: 3, stale: true };
  h.r.render().setDryRun(true); h.r.render().setSide("SELL");
  await h.r.settle();
  h.calls.capability.at(-1).resolve(h.capability(h.calls.capability.at(-1)));
  let current = await h.r.settle();
  assert.equal(current.maxQuantity, 3); assert.equal(current.quantityPending, true);
  for (const quantity of ["5", "10"]) {
    current.setQuantity(quantity);
    assert.equal(h.r.render().submitDisabledReason, "실제 보유 수량을 초과했습니다");
  }
  current.applyRatio(0.5); assert.equal(h.r.render().state.quantity, "1");
  h.r.key("3"); current = h.r.render();
  assert.equal(current.state.quantity, "3"); assert.equal(current.submitDisabledReason, null);
  // Pending passive listener must also stop using that limit when account disappears.
  h.props.account = undefined; h.props.position = undefined;
  h.r.render().setQuantity("100");
  current = h.r.render();
  assert.equal(current.submitDisabledReason, "보유 수량 확인 중");
  current.applyRatio(1); h.r.key("3"); assert.equal(h.r.render().state.quantity, "100");
});

test("F2 C: KR market quote ticks reuse price-zero buyable and shortcuts; limit edits requery", async () => {
  const h = await readyOrder();
  h.r.render().setDryRun(true); h.r.render().setPriceType("market");
  await h.r.settle();
  assert.equal(h.calls.buyable.at(-1).args[0].price, 0);
  h.calls.buyable.at(-1).resolve({ status: "success", data: { amount: 300, quantity: 3 } });
  await h.r.settle();
  const count = h.calls.buyable.length;
  h.r.defer(true); h.props.lastPrice = 110;
  let current = h.r.render();
  assert.equal(current.state.buyableLoading, false); assert.equal(current.maxQuantity, 3);
  h.r.key("3"); assert.equal(h.r.render().state.quantity, "3");
  current.applyRatio(0.5); assert.equal(h.r.render().state.quantity, "1");
  h.r.defer(false); await h.r.settle();
  assert.equal(h.calls.buyable.length, count);
  h.r.render().setPriceType("limit"); h.r.render().setPrice("120");
  current = h.r.render();
  assert.equal(current.maxQuantity, 0); assert.equal(current.submitDisabledReason, "매수 가능 수량 확인 중");
  await h.r.settle();
  assert.equal(h.calls.buyable.length, count + 1); assert.equal(h.calls.buyable.at(-1).args[0].price, 120);
});

test("SW-P1 D01: same-input retry recovers, late previous-input success is ignored", async () => {
  const h = await readyOrder();
  h.r.render().setPrice("200"); await h.r.settle();
  const old = h.calls.buyable.at(-1);
  h.r.render().setPrice("300"); await h.r.settle();
  h.calls.buyable.at(-1).reject(new Error("fixture failure"));
  let c = await h.r.settle();
  assert.equal(c.state.buyableLoading, false); assert.ok(c.state.buyableError);
  const previous = h.calls.buyable.at(-1).args;
  c.retryBuyable(); await h.r.settle();
  assert.deepEqual(h.calls.buyable.at(-1).args, previous);
  old.resolve({ status: "success", data: { amount: 9000, quantity: 90 } });
  await h.r.settle(); assert.equal(h.r.render().maxQuantity, 0);
  h.calls.buyable.at(-1).resolve({ status: "success", data: { amount: 600, quantity: 2 } });
  c = await h.r.settle(); assert.equal(c.maxQuantity, 2); assert.equal(c.state.buyableError, null);
});

test("SW-P1 D02: market uncalculable is not zero; explicit zero still blocks", async () => {
  const h = await readyOrder(); h.r.render().setPriceType("market"); await h.r.settle();
  assert.equal(h.calls.buyable.at(-1).args[0].price, 0);
  h.calls.buyable.at(-1).resolve({ status: "success", data: { amount: 1000, quantity: null, quantity_state: "unavailable" } });
  let c = await h.r.settle(); c.setConfirmLive(true); c = await h.r.settle();
  assert.equal(c.submitDisabledReason, null);
  assert.match(renderToStaticMarkup(createElement(h.Panel, { presentation: KR_PRESENTATION, controller: c })), /계산 불가/);
  c.retryBuyable(); await h.r.settle();
  h.calls.buyable.at(-1).resolve({ status: "success", data: { amount: 0, quantity: 0, quantity_state: "actual" } });
  c = await h.r.settle(); assert.equal(c.submitDisabledReason, "매수 가능 수량을 초과했습니다");
});

test("SW-P1 D03: market tick preserves pending preview and confirmation; input change cancels", async () => {
  const h = orderHarness("kr", true); await h.r.settle();
  h.calls.capability.at(-1).resolve(h.capability(h.calls.capability.at(-1))); await h.r.settle();
  h.r.render().setPriceType("market"); await h.r.settle();
  h.calls.buyable.at(-1).resolve({ status: "success", data: { amount: 1000, quantity: 10 } });
  await h.r.settle(); h.r.render().setConfirmLive(true); await h.r.settle();
  const submission = h.r.render().submit();
  h.calls.capability.at(-1).resolve(h.capability(h.calls.capability.at(-1))); await h.r.settle();
  assert.equal(h.calls.preview.at(-1).args[0].price, 0);
  h.props.lastPrice = 101; await h.r.settle();
  h.calls.preview.at(-1).resolve({ capability_revision: "fixture", normalized_price: 0, resolved_venue: "KRX", capability: {} });
  let c = await h.r.settle(); assert.ok(c.state.confirmation);
  h.props.lastPrice = 102; c = await h.r.settle(); assert.ok(c.state.confirmation);
  c.setQuantity("2"); await h.r.settle(); await submission;
  assert.equal(h.r.render().state.confirmation, null);
});

test("SW-P1 DESK-31/34: untouched price follows quote; edited price and safety defaults persist", async () => {
  const h = await readyOrder();
  assert.equal(h.r.render().state.dryRun, false); assert.equal(h.r.render().state.confirmLive, false);
  h.props.lastPrice = 103; await h.r.settle(); assert.equal(h.r.render().state.price, "103");
  h.r.render().setPrice("99"); h.props.lastPrice = 104; await h.r.settle(); assert.equal(h.r.render().state.price, "99");
  h.calls.buyable.at(-1).resolve({ status: "success", data: { amount: 0, quantity: 0 } });
  let c = await h.r.settle();
  const html = () => renderToStaticMarkup(createElement(h.Panel, { presentation: KR_PRESENTATION, controller: c }));
  assert.doesNotMatch(html(), /수량을 초과|dry-run|broker write|실전 보호 헤더/);
  c.setQuantity("2"); c = await h.r.settle(); assert.match(html(), /수량을 초과/);
});

test("SW-P1-F1 B1: order result and Korean actions survive; diagnostics and raw English do not", async () => {
  const h = await readyOrder();
  const c = h.r.render();
  const render = (error: string | null, reason: string | null = null) => renderToStaticMarkup(createElement(h.Panel, {
    presentation: KR_PRESENTATION, controller: { ...c, submitDisabledReason: reason, state: { ...c.state, error } },
  }));
  const envelope = { message: "LS 주문 전송 후 브로커 응답을 확인하지 못해 결과가 미확정입니다.", hint: "같은 주문을 다시 보내지 말고 LS 주문·체결 내역을 먼저 확인해 주세요.", retryable: false, error_code: "result_indeterminate", trace_id: "fixture-trace", upstream_status: "502" };
  // Both domestic and overseas formatters feed this same ticket for submit/amend/cancel.
  for (const error of [formatMutationErrorMessage(envelope, "주문 실패"), formatMutationErrorMessage(new ApiError(502, envelope.message, envelope), "주문 실패")]) {
    const html = render(error);
    assert.match(html, /결과 미확정 주문이 있습니다/); assert.match(html, /주문 내역을 확인한 뒤 다시 주문/);
    assert.doesNotMatch(html, /재시도 가능:/);
    assert.doesNotMatch(html, /result_indeterminate|fixture-trace|Upstream|잠시 후 다시 시도/);
  }
  const sor = formatMutationErrorMessage({ error_code: "investor-exchange-not-integrated" }, "주문 실패");
  assert.match(render(sor), /토스 계좌의 투자자지시 거래소를 통합\(SOR\)으로 설정/);
  for (const reason of ["한국투자증권 인증 후 주문할 수 있습니다", "거래일·거래소 또는 주문 정책이 변경되었습니다. 다시 확인해 주세요"]) {
    assert.ok(render(null, reason).includes(reason));
  }
  for (const raw of ["Failed to fetch", "upstream rejected order"]) {
    const html = render(formatMutationErrorMessage(new Error(raw), "주문 실패")); assert.ok(!html.includes(raw));
    assert.match(html, /주문을 처리하지 못했습니다/);
    assert.doesNotMatch(html, /잠시 후 다시 시도/);
  }
  assert.match(render("주문 수량을 확인해 주세요"), /주문 수량을 확인해 주세요/);
  assert.match(render("LS증권 주문 내역을 확인해 주세요"), /LS증권 주문 내역/);
  assert.doesNotMatch(render("LS증권 주문 내역을 확인해 주세요"), /증권증권/);
  assert.doesNotMatch(render(null), /결과를 확인하지 못했습니다/);
});

test("SW-P1-F1 N3: failed or unsupported calendar blocks; same-input retry recovers", async (t) => {
  t.mock.timers.enable({ apis: ["Date"], now: Date.parse("2026-10-20T15:00:00Z") });
  const h = orderHarness("us"); await h.r.settle();
  h.calls.capability.at(-1).resolve(h.capability(h.calls.capability.at(-1), {
    broker_capabilities: { overseas_reference: true, requires_account_auth: false },
  }));
  await h.r.settle();
  h.calls.buyable.at(-1).resolve({ status: "success", data: { amount: 1000, quantity: 10 } });
  h.r.render().setConfirmLive(true);
  h.calls.reference.at(-1).resolve({ info: {} });
  h.calls.calendar.at(-1).reject(new Error("fixture calendar failure"));
  let c = await h.r.settle();
  assert.equal(c.route, null); assert.equal(c.submitDisabledReason, "장 달력 확인 실패");
  assert.match(renderToStaticMarkup(createElement(h.Panel, { presentation: KR_PRESENTATION, controller: c })), /장 달력 다시 조회/);
  const previous = h.calls.calendar.at(-1).args;
  c.retryReference(); assert.equal(h.r.render().route, null); await h.r.settle();
  assert.deepEqual(h.calls.calendar.at(-1).args, previous);
  h.calls.reference.at(-1).resolve({ info: {} });
  h.calls.calendar.at(-1).resolve({ supported: false, markets: [] });
  c = await h.r.settle(); assert.equal(c.submitDisabledReason, "장 달력 확인 실패");
  c.retryReference(); await h.r.settle();
  h.calls.reference.at(-1).resolve({ info: {} });
  h.calls.calendar.at(-1).resolve({ supported: true, markets: [{ productTypeCode: "512" }] });
  c = await h.r.settle(); assert.equal(c.route, "order"); assert.equal(c.submitDisabledReason, null);
});

test("SW-P1-F1 N4: estimated quantity warns without a cap; actual quantity still caps", async () => {
  const h = await readyOrder();
  h.r.render().setConfirmLive(true); h.r.render().setQuantity("5"); h.r.render().retryBuyable(); await h.r.settle();
  h.calls.buyable.at(-1).resolve({ status: "success", data: { amount: 100, quantity: 1, quantity_state: "estimated" } });
  let c = await h.r.settle(); assert.equal(c.submitDisabledReason, null); assert.equal(c.maxQuantity, 1);
  let html = renderToStaticMarkup(createElement(h.Panel, { presentation: KR_PRESENTATION, controller: c }));
  assert.match(html, /계산값 1주/); assert.match(html, /주문 가능 여부는 증권사에서 확인/);
  c.retryBuyable(); await h.r.settle();
  h.calls.buyable.at(-1).resolve({ status: "success", data: { amount: 100, quantity: 1, quantity_state: "actual" } });
  c = await h.r.settle(); assert.equal(c.submitDisabledReason, "매수 가능 수량을 초과했습니다");
  html = renderToStaticMarkup(createElement(h.Panel, { presentation: KR_PRESENTATION, controller: c }));
  assert.doesNotMatch(html, /추정치|추정 1주/);
  c.setQuantity("1"); assert.equal(h.r.render().submitDisabledReason, null);
});

test("SW-P1-F1 N8: suggested KIS switch renders its existing action only when offered", async () => {
  const h = await readyOrder(); const c = h.r.render(); let selected = 0;
  const props = { presentation: KR_PRESENTATION, controller: { ...c, market: "us", selectSuggestedProvider: () => { selected++; } } };
  assert.match(renderToStaticMarkup(createElement(h.Panel, props)), /한국투자증권으로 전환/);
  const find = (node: Value): Value => {
    if (node?.type === "button" && node.props.children === "한국투자증권으로 전환") return node;
    for (const child of [node?.props?.children].flat(Infinity).filter(Boolean)) { const match = find(child); if (match) return match; }
  };
  find(h.Panel(props)).props.onClick(); assert.equal(selected, 1);
  assert.doesNotMatch(renderToStaticMarkup(createElement(h.Panel, { ...props, controller: { ...props.controller, selectSuggestedProvider: null } })), /한국투자증권으로 전환/);
});

test("SW-P1-F1 N9: mock-unsupported order reads differ from delay and successful empty", () => {
  const Panel = load("DeskFeaturePanels.tsx", runtime(), {}).DeskOrderActivityPanel;
  const render = (phase: string, reason?: string) => renderToStaticMarkup(createElement(Panel, {
    presentation: KR_PRESENTATION, orders: [], status: { phase: "live" },
    meta: { pendingStatus: { phase, reason }, syncedAt: "10:00" }, historyStatus: { phase, reason },
  }));
  const unsupported = render("failed", "모의투자 TR 이 아닙니다");
  assert.match(unsupported, /모의 계좌 미지원/); assert.doesNotMatch(unsupported, /지연|0건|미체결 주문이 없습니다/);
  assert.match(render("failed", "응답 지연"), /조회 지연/);
  assert.match(render("live"), /0건/); assert.doesNotMatch(render("live"), /모의 계좌 미지원|조회 지연/);
});


test("F1 original KIS venue missing blocks cancel/modify before any order API; normal venue survives request DTO", async () => {
  const h = await readyOrder(); h.broker.provider = "kis";
  await h.r.settle(); h.calls.capability.at(-1).resolve(h.capability(h.calls.capability.at(-1)));
  await h.r.settle(); h.r.render().setDryRun(true); await h.r.settle();
  const order = { orderNo: "7", code: "005930", openQty: 2, side: "매수", orderVenue: "" };
  await h.r.render().cancel(order); assert.equal(h.r.render().state.error, "원주문 거래소 확인 실패");
  await h.r.render().modify(order, 1, 10); assert.equal(h.r.render().state.error, "원주문 거래소 확인 실패");
  // Normal venue reaches the deliberately forbidden mock, proving the guard is conditional.
  await h.r.render().cancel({ ...order, orderVenue: "NXT" });
  assert.notEqual(h.r.render().state.error, "원주문 거래소 확인 실패");
});

test("F1 financial bars render failed/missing separately from numeric zero without NaN", () => {
  const r = runtime();
  const { DeskFinancialBars } = load("DeskFeaturePanels.tsx", r, {});
  const html = renderToStaticMarkup(createElement(DeskFinancialBars, { theme: "light", financials: {
    years: ["2023", "2024", "2025", "2026"], series: [{ label: "매출", values: [0, null, 0], unit: "억원", failedPeriods: ["2025"] }],
  } }));
  assert.match(html, /2023 매출 0 억원/); assert.match(html, /2024 매출 · 자료 없음/);
  assert.match(html, /2025 매출 · 조회 실패/); assert.match(html, /2026 매출 · 조회 실패/);
  assert.doesNotMatch(html, /NaN/);
});


test("F6 supersedes F3 N3: rejection, pre-send refusal and indeterminate result keep distinct actions", async () => {
  const h = await readyOrder();
  const c = h.r.render();
  const render = (error: string | null, reason: string | null = null) => renderToStaticMarkup(createElement(h.Panel, {
    presentation: KR_PRESENTATION, controller: { ...c, submitDisabledReason: reason, state: { ...c.state, error } },
  }));
  const blocked = render(null, "venue_unavailable_for_symbol");
  assert.match(blocked, /이 종목은 선택한 거래소에서 주문할 수 없습니다/);
  assert.doesNotMatch(blocked, /미확정|다시 보내지|venue_unavailable/);
  assert.match(render(null, "주문 수량을 확인해 주세요"), /주문 수량을 확인해 주세요/);
  const timeout = render(formatMutationErrorMessage({ message: "dial tcp: connection refused", error_code: "upstream_unreachable", retryable: true, hint: "KIS upstream 또는 core-engine 연결 상태를 확인한 뒤 다시 시도해 주세요." }, "주문 실패"));
  assert.equal((timeout.match(/다시 시도/g) ?? []).length, 1);
  const rejected = render(formatMutationErrorMessage({ message: "upstream denied", error_code: "upstream_rejected", retryable: false }, "주문 실패"));
  assert.match(rejected, /주문이 거절되었습니다/); assert.doesNotMatch(rejected, /미확정|재시도 가능/);
  assert.doesNotMatch(timeout, /다시 보내지|미확정|upstream|core-engine|deadline/);
  const unknown = formatMutationErrorMessage({ message: "result unknown", error_code: "result_indeterminate", retryable: false }, "주문 실패");
  assert.match(render(unknown), /주문 내역을 확인한 뒤 다시 주문/);
  // Restore a stored lock independently of transient reducer error.
  lockOrderResult(orderResultLockKey(h.broker.provider, h.broker.profile, "kr", h.props.code));
  const locked = h.r.render();
  assert.match(locked.submitDisabledReason, /결과 미확정/);
  await locked.submit();
  assert.match(h.r.render().submitDisabledReason, /결과 미확정/);
  const key = orderResultLockKey(h.broker.provider, h.broker.profile, "kr", h.props.code);
  clearOrderResultLock(key, readOrderResultLock(key));
});

test("F3 N4: unresolved exchange has no transmission venue", async () => {
  const h = await readyOrder("us");
  h.props.exchange = undefined;
  const c = await h.r.settle();
  const html = renderToStaticMarkup(createElement(h.Panel, { presentation: KR_PRESENTATION, controller: c }));
  assert.equal(c.transmissionVenue, "");
  assert.match(c.disabledReason, /거래소 확인 필요/);
  assert.doesNotMatch(html, /전송 거래소/);
});

test("F4 N1: account/symbol lock survives switching; explicit successful read only; cancellation remains callable", async () => {
  const h = await readyOrder();
  const key = orderResultLockKey(h.broker.provider, h.broker.profile, "kr", h.props.code);
  lockOrderResult(key);
  try {
    h.r.render().setConfirmLive(true);
    assert.match(h.r.render().submitDisabledReason, /결과 미확정/);
    h.props.code = "000660";
    assert.doesNotMatch(h.r.render().submitDisabledReason ?? "", /결과 미확정/);
    // 전환 효과가 끝난 뒤 정정을 호출한다(전환 첫 프레임은 빈 상태다).
    await h.r.settle();
    // An order row for the locked symbol must stay locked even from another symbol.
    await h.r.render().modify({ orderNo: "fixture", code: "005930" }, 1, 100);
    assert.match(h.r.render().state.error, /결과 미확정/);
    h.props.code = "005930";
    await h.r.settle();
    assert.match(h.r.render().submitDisabledReason, /결과 미확정/);
    h.broker.profile = "paper";
    assert.doesNotMatch(h.r.render().submitDisabledReason ?? "", /결과 미확정/);
    h.broker.profile = "prod";
    // Return to the original settled policy before checking the cancel guard.
    await h.r.settle();
    h.calls.capability.at(-1).resolve(h.capability(h.calls.capability.at(-1))); await h.r.settle();
    h.r.render().setConfirmLive(true);
    await h.r.render().cancel({ orderNo: "fixture", code: "005930", openQty: 1 });
    assert.match(h.r.render().state.error, /order API must not be called/); // reached the synthetic API stub
    assert.ok(readOrderResultLock(key));
    h.props.onCheckOrders = async () => false;
    await h.r.render().checkOrders(); assert.ok(readOrderResultLock(key));
    const response = deferred(); h.props.onCheckOrders = () => response.promise;
    const checking = h.r.render().checkOrders();
    assert.ok(readOrderResultLock(key)); response.resolve(true); await checking;
    assert.equal(readOrderResultLock(key), 0);
    assert.doesNotMatch(h.r.render().submitDisabledReason ?? "", /결과 미확정/);
  } finally { clearOrderResultLock(key, readOrderResultLock(key)); }
});

test("F4 N1: sessionStorage restores a fresh module; denied storage retains memory; older read cannot clear new result", () => {
  const original = path.resolve("src/components/markets/shared/desk/order-result-lock.ts");
  const js = ts.transpileModule(readFileSync(original, "utf8"), { compilerOptions: { module: ts.ModuleKind.CommonJS } }).outputText;
  const data = new Map<string, string>();
  const storage = { getItem: (key: string) => data.get(key) ?? null, setItem: (key: string, value: string) => data.set(key, value), removeItem: (key: string) => data.delete(key) };
  const fresh = (sessionStorage: Value) => {
    const exports: Value = {};
    const requireStub = (name: string) => {
      if (name === "@/generated/frontend-shared/utils/listener-hub") return { createListenerHub };
      throw new Error(`unexpected require: ${name}`);
    };
    new Function("exports", "window", "require", js)(exports, { sessionStorage }, requireStub);
    return exports;
  };
  const first = fresh(storage); first.lockOrderResult("fixture");
  const reloaded = fresh(storage); const version = reloaded.readOrderResultLock("fixture"); assert.ok(version);
  reloaded.lockOrderResult("fixture"); reloaded.clearOrderResultLock("fixture", version); assert.ok(reloaded.readOrderResultLock("fixture"));
  reloaded.clearOrderResultLock("fixture", reloaded.readOrderResultLock("fixture")); assert.equal(fresh(storage).readOrderResultLock("fixture"), 0);
  const denied = fresh(new Proxy({}, { get() { throw new Error("storage denied"); } }));
  denied.lockOrderResult("fixture"); assert.ok(denied.readOrderResultLock("fixture"));
  denied.clearOrderResultLock("fixture", denied.readOrderResultLock("fixture")); assert.equal(denied.readOrderResultLock("fixture"), 0);
});

test("F4 N1: explicit list query accepts complete success and rejects partial failure", async () => {
  const h = liveHarness(); await h.r.settle();
  const checking = h.r.render().checkOrders();
  h.calls.Orders.at(-1).resolve({ retainOrders: true, overlay: { orders: [], orderMeta: {}, orderHistory: { phase: "failed" } } });
  assert.equal(await checking, false);
  const next = h.r.render().checkOrders();
  h.calls.Orders.at(-1).resolve({ overlay: { orders: [], orderMeta: {}, orderHistory: { phase: "live" } } });
  assert.equal(await next, true);
});


for (const [operation, failure] of [
  ["submit", new TypeError("Failed to fetch")],
  ["modify", new ApiError(504, "Gateway Timeout")],
] as const) test(`F5 B1: ${operation} without server classification locks uncertain result`, async () => {
  const { h, run, key } = await failedMutation(operation, failure);
  try {
    await run;
    const c = h.r.render();
    assert.ok(readOrderResultLock(key));
    const html = renderToStaticMarkup(createElement(h.Panel, { presentation: KR_PRESENTATION, controller: c }));
    assert.match(html, /결과 미확정 주문이 있습니다/);
    assert.doesNotMatch(html, /처리하지 못했습니다|Gateway Timeout|Failed to fetch/);
    assert.match(c.submitDisabledReason, /결과 미확정/);
  } finally { clearOrderResultLock(key, readOrderResultLock(key)); }
});

function failedMutation(operation: "submit" | "modify", failure: Error) {
  return confirmedMutation(operation, async () => { throw failure; });
}

async function confirmedMutation(operation: "submit" | "modify", send: (request: Value) => Promise<Value>) {
  const h = orderHarness("kr", true, send);
  await h.r.settle();
  h.calls.capability.at(-1).resolve(h.capability(h.calls.capability.at(-1))); await h.r.settle();
  h.calls.buyable.at(-1).resolve({ status: "success", data: { amount: 1000, quantity: 10 } });
  await h.r.settle(); h.r.render().setConfirmLive(true); await h.r.settle();
  const run = operation === "submit" ? h.r.render().submit() : h.r.render().modify({ orderNo: "F5", code: "005930", side: "매수", qty: 1, openQty: 1, status: "접수", orderVenue: "KRX" }, 1, 100);
  h.calls.capability.at(-1).resolve(h.capability(h.calls.capability.at(-1))); await h.r.settle();
  const resolution = { capability_revision: "fixture", normalized_price: 100, resolved_venue: "KRX", capability: {} };
  h.calls.preview.at(-1).resolve(resolution); await h.r.settle();
  assert.ok(h.r.render().state.confirmation);
  h.r.render().confirmOrder(true); await h.r.settle();
  h.calls.preview.at(-1).resolve(resolution); await h.r.settle();
  return { h, run, key: orderResultLockKey(h.broker.provider, h.broker.profile, "kr", h.props.code) };
}

test("W#35 신규·정정은 미전송 세션 거절만 잠금 없이 처리한다", async (t) => {
  t.after(() => endWebSession("logout"));
  const abortMessage = "세션이 종료되어 요청을 보내지 않았습니다";
  let response = deferred();
  const fetchPaths: string[] = [];
  t.mock.method(globalThis, "fetch", (input: string, init?: RequestInit) => {
    if (input === "/auth/status") return Promise.resolve(Response.json({ configured: true, authenticated: true }));
    assert.equal(init?.method, "POST");
    fetchPaths.push(new URL(input).pathname);
    return response.promise;
  });

  const operations = [
    ["submit", executeOrder, "/api/orders/execute"],
    ["modify", modifyOrder, "/api/orders/modify"],
  ] as const;
  for (const [operation, send, expectedPath] of operations) {
    response = deferred();
    await checkWebSession();
    const sent = await confirmedMutation(operation, send);
    try {
      assert.deepEqual(fetchPaths.splice(0), [expectedPath]);
      response.reject(new DOMException(abortMessage, "AbortError"));
      await sent.run;
      assert.equal(sent.h.r.render().state.error, ORDER_RESULT_LOCK_MESSAGE);
      assert.ok(readOrderResultLock(sent.key) > 0);
    } finally {
      clearOrderResultLock(sent.key, readOrderResultLock(sent.key));
    }

    endWebSession("logout");
    let attempts = 0;
    const refused = await confirmedMutation(operation, request => {
      attempts += 1;
      return send(request);
    });
    try {
      await refused.run;
      assert.equal(attempts, 1);
      assert.deepEqual(fetchPaths, []);
      assert.equal(refused.h.r.render().state.error, `${abortMessage}. 다시 로그인해 주세요.`);
      assert.equal(readOrderResultLock(refused.key), 0);
    } finally {
      clearOrderResultLock(refused.key, readOrderResultLock(refused.key));
    }
  }
});

test("F5 B1/N3: classified rejection stays unlocked and preserves Korean server message", async () => {
  for (const message of ["upstream denied", "주문가능금액을 초과했습니다", "주문가능금액 500원을 초과했습니다"]) {
    const { h, run, key } = await failedMutation("submit", new ApiError(422, message, { message, error_code: "upstream_rejected", retryable: false }));
    try {
      await run;
      assert.equal(readOrderResultLock(key), 0);
      const html = renderToStaticMarkup(createElement(h.Panel, { presentation: KR_PRESENTATION, controller: h.r.render() }));
      assert.match(html, message === "upstream denied" ? /주문이 거절되었습니다/ : new RegExp(message));
      assert.doesNotMatch(html, /미확정|upstream denied|오류 코드/);
    } finally { clearOrderResultLock(key, readOrderResultLock(key)); }
  }
});

test("F5 N1: unsupported history needs fresh pending success and explicit confirmation", async () => {
  const live = liveHarness(); await live.r.settle();
  const patch = buildOrdersPatch({ orders: [], historyUnsupported: true, historyError: new Error("미지원"), timeLabel: "10:00", partialNote: undefined });
  const query = live.r.render().checkOrders(); live.calls.Orders.at(-1).resolve(patch);
  assert.equal(await query, "history_unsupported");
  const failed = live.r.render().checkOrders();
  live.calls.Orders.at(-1).resolve({ ...patch, overlay: { ...patch.overlay, orderMeta: { pendingStatus: { phase: "failed" } } } });
  assert.equal(await failed, false);
  const h = await readyOrder(); const key = orderResultLockKey(h.broker.provider, h.broker.profile, "kr", h.props.code);
  lockOrderResult(key);
  try {
    h.props.onCheckOrders = async () => "history_unsupported";
    await h.r.render().checkOrders(); assert.ok(readOrderResultLock(key));
    let c = h.r.render();
    assert.equal(c.resultUnlockPending, true);
    const html = renderToStaticMarkup(createElement(h.Panel, { presentation: KR_PRESENTATION, controller: c }));
    assert.match(html, /이 계좌는 주문 이력 조회를 지원하지 않습니다/);
    assert.match(html, /증권사에서 주문 결과를 확인했습니다/);
    c.confirmResultUnlock(false); assert.ok(readOrderResultLock(key));
    await h.r.render().checkOrders(); h.r.render().confirmResultUnlock(true);
    assert.equal(readOrderResultLock(key), 0);
    // A later unknown result invalidates an already open confirmation.
    lockOrderResult(key); await h.r.render().checkOrders(); lockOrderResult(key);
    c = h.r.render(); c.confirmResultUnlock(true); assert.ok(readOrderResultLock(key));
  } finally { clearOrderResultLock(key, readOrderResultLock(key)); }
});


test("F5 N2: short unsupported reason retains the controller slot classification", () => {
  const h = controllerHarness();
  h.data.status.flow = { origin: "empty", error: "이 시장은 지원하지 않습니다", loading: false } as Value;
  assert.equal(h.r.render().slot("flow").phase, "unsupported");
  assert.equal(h.r.render().slot("flow").reason, "이 시장은 지원하지 않습니다");
});

// F6: accepted-but-unreadable, core deadline and broker 504 must all lock.
// Include the old gateway envelope for each cause: error_code alone is not proof.
for (const [index, message] of ["parse order response", "context deadline exceeded", "order failed: status=504 body=Gateway Timeout"].entries()) {
  for (const legacy of [false, true]) test(`F6 B1: ${index} ${legacy ? "legacy" : "current"} unknown result locks`, async () => {
    const error_code = legacy ? index === 0 ? "mutation_failed" : "upstream_unreachable" : "result_indeterminate";
    const { h, run, key } = await failedMutation(index === 1 ? "modify" : "submit", new ApiError(502, message, { message, error_code, retryable: legacy && index !== 0 }));
    try {
      await run;
      assert.ok(readOrderResultLock(key));
      const c = h.r.render();
      assert.match(c.submitDisabledReason, /결과 미확정/);
      const html = renderToStaticMarkup(createElement(h.Panel, { presentation: KR_PRESENTATION, controller: c }));
      assert.match(html, /결과 미확정 주문/);
      assert.doesNotMatch(html, /처리하지 못했습니다|다시 시도|Gateway Timeout|deadline|parse order/);
    } finally { clearOrderResultLock(key, readOrderResultLock(key)); }
  });
}

test("F6 controls: pre-send refusal can retry; Korean rejection strips only diagnostic suffix; invalid request has no prefix", async () => {
  for (const [error_code, message, hint, expected] of [
    ["upstream_unreachable", "dial tcp: connection refused", "", /주문 연결에 실패했습니다/],
    ["upstream_rejected", "주문가능금액 500원을 초과했습니다(APBK0952)", "", /주문가능금액 500원을 초과했습니다/],
    ["invalid_request", "invalid json body", "주문 요청을 확인해 주세요.", /주문 요청을 확인해 주세요/],
  ] as const) {
    const { h, run, key } = await failedMutation("submit", new ApiError(400, message, { message, hint, error_code, sent: error_code === "upstream_unreachable" ? false : undefined, retryable: error_code === "upstream_unreachable" }));
    try {
      await run;
      assert.equal(readOrderResultLock(key), 0);
      const html = renderToStaticMarkup(createElement(h.Panel, { presentation: KR_PRESENTATION, controller: h.r.render() }));
      assert.match(html, expected);
      assert.doesNotMatch(html, /APBK0952|안내:|미확정/);
      assert.match(formatMutationErrorMessage({ message, error_code }, ""), new RegExp(error_code));
    } finally { clearOrderResultLock(key, readOrderResultLock(key)); }
  }
});

test("F6: indeterminate cancel reports uncertainty without creating a submit/amend lock", async () => {
  const message = "주문 결과 미확정";
  const h = orderHarness("kr", true, async () => { throw new ApiError(502, message, { message, error_code: "result_indeterminate", retryable: false }); });
  await h.r.settle();
  h.calls.capability.at(-1).resolve(h.capability(h.calls.capability.at(-1))); await h.r.settle();
  h.r.render().setConfirmLive(true); await h.r.settle();
  const key = orderResultLockKey(h.broker.provider, h.broker.profile, "kr", h.props.code);
  await h.r.render().cancel({ orderNo: "fixture", code: "005930", openQty: 1, orderVenue: "KRX" });
  assert.match(h.r.render().state.error, /미확정/);
  assert.equal(readOrderResultLock(key), 0);
});

for (const [name, status, payload, locked, expected] of [
  ["KIS aftermarket", 200, {message:"현재 세션에서 지원하지 않는 가격조건 (세션: KRX 애프터마켓)",error_code:"invalid_request"}, false, "현재 세션에서 지원하지 않는 가격조건 · KRX 애프터마켓"],
  ["plain Korean amount",400,{message:"주문가능금액 500원을 초과했습니다"},true,"결과 미확정"],
  ["LS venue",400,{sent:false,error_code:"invalid_request",message:"주문 거래소를 선택해 주세요"},false,"주문 거래소를 선택해 주세요"],
  ["Toss stop",400,{sent:false,error_code:"invalid_request",message:"토스증권 스톱 주문 미지원"},false,"토스증권 스톱 주문 미지원"],
  ["Kiwoom rejection",422,{error_code:"upstream_rejected",message:"주문가능금액을 초과했습니다(20)"},false,"주문가능금액을 초과했습니다"],
  ["LS timeout",502,{code:"upstream_error",message:"LS 응답 시간 초과"},true,"결과 미확정"],
  ["Kiwoom timeout",408,{code:"http_error",message:"키움 응답 시간 초과"},true,"결과 미확정"],
  ["Toss timeout",504,{code:"upstream_timeout",message:"토스 응답 시간 초과"},true,"결과 미확정"],
  ["KIS parse",200,undefined,true,"결과 미확정"],
  ["no envelope",400,undefined,true,"결과 미확정"],
] as const) test(`F7 outcome: ${name}`, async()=>{
  const {h,run,key}=await failedMutation(name==="Kiwoom rejection"?"modify":"submit",new ApiError(status,payload?.message??"parse order response",payload));
  try {
    await run;assert.equal(readOrderResultLock(key)>0,locked);
    const html=renderToStaticMarkup(createElement(h.Panel,{presentation:KR_PRESENTATION,controller:h.r.render()}));
    assert.ok(html.includes(expected),html);
    if(!locked)assert.doesNotMatch(html,/미확정|세션:|\(20\)/);
  } finally {clearOrderResultLock(key,readOrderResultLock(key));}
});

test("SW-INT2-F5: unknown order quantity shows 「—」, never 0; cancel stays, amend needs a known quantity", () => {
  const r = runtime();
  const exported = load("DeskFeaturePanels.tsx", r, {}).DeskOrderActivityPanel;
  const component = exported.type ?? exported;
  const nodes = (node: Value): Value[] => !node || typeof node !== "object" ? []
    : Array.isArray(node) ? node.flatMap(nodes) : [node, ...nodes(node.props?.children)];
  const texts = (node: Value): string[] => node == null || typeof node === "boolean" ? []
    : typeof node !== "object" ? [String(node)] : Array.isArray(node) ? node.flatMap(texts) : texts(node.props?.children);
  const props: Value = { presentation: KR_PRESENTATION, meta: {}, onCancel: async () => {}, onModify: async () => {},
    orders: [{ orderNo: "u1", qty: null, openQty: null, price: 100, status: "접수", side: "매수", time: "09:00", fromPending: true }] };
  r.mount(() => component(props));
  const unknownRow = nodes(r.render()).find(node => node.type === "tr" && nodes(node).some(child => child.type === "button"));
  const unknownText = texts(unknownRow).join("");
  assert.match(unknownText, /—/);
  assert.doesNotMatch(unknownText, /0주/);
  const buttons = nodes(unknownRow).filter(node => node.type === "button");
  assert.equal(buttons.find(node => node.props.children === "취소").props.disabled, false);
  assert.equal(buttons.find(node => node.props.children === "정정").props.disabled, true);
  // SW-INT2-F6 N-F5-1: 이력에만 있는 미확인 행은 미체결 표(취소 버튼)에 오르지 않는다.
  props.orders = [{ ...props.orders[0], fromPending: undefined }];
  assert.equal(nodes(r.render()).filter(node => node.type === "button" && node.props.children === "취소").length, 0);
  // 정상 대조: 수량을 알면 그대로 보이고 정정도 된다.
  props.orders = [{ ...props.orders[0], qty: 5, openQty: 3 }];
  const knownRow = nodes(r.render()).find(node => node.type === "tr" && nodes(node).some(child => child.type === "button"));
  assert.match(texts(knownRow).join(""), /5주.*3주/);
  assert.equal(nodes(knownRow).find(node => node.type === "button" && node.props.children === "정정").props.disabled, false);
});

test("SW-INT2-F6 N-F5-2: a fill notice on an unknown-quantity row never asserts 부분체결", async () => {
  const { mergeOrderNotice } = await import("./live/useDeskLiveData");
  const row = { orderNo: "9", orderDate: "20261021", code: "AAPL", qty: null, openQty: null, status: "접수", side: "매수", time: "09:00", priceType: "지정가", price: 10 } as Value;
  const notice = { orderNo: "9", orderDate: "20261021", code: "AAPL", name: "애플", side: "매수", fillQty: 1, fillPrice: 10, fillTime: "10:00:00", orderQty: 3, isFill: true, isRejected: false, isAccepted: false } as Value;
  const partial = mergeOrderNotice([row], notice)[0];
  assert.equal(partial.status, "접수"); assert.equal(partial.openQty, null); assert.equal(partial.qty, 3);
  const complete = mergeOrderNotice([row], { ...notice, fillQty: 3 })[0];
  assert.equal(complete.status, "체결"); assert.equal(complete.openQty, 0);
  const noOrderQty = mergeOrderNotice([row], { ...notice, orderQty: 0 })[0];
  assert.equal(noOrderQty.status, "접수"); assert.equal(noOrderQty.qty, null);
});


test("LIVE3 N1: 무체결은 HTTP 지연이 아니며 실제 연결 실패·새 틱 복구는 유지된다", async () => {
  const h = liveHarness();
  // This hook-only fixture has no chart DOM/adoption consumer: isolate the general HTTP-slot deadline.
  h.props.entryVisible = false;
  h.adapter.openQuoteStream = () => () => {};
  await h.r.settle();
  assert.equal(h.calls.Candles.length, 1, "the pending HTTP candle request remains active without a display-adoption consumer");
  // 장후 마지막 호가는 REST 조회 성공으로 판정한다. 틱은 한 건도 오지 않는다.
  h.calls.Orderbook.at(-1).resolve({ overlay: { asks: [], bids: [] } });
  await h.r.settle();
  for (const tick of h.r.timers.values()) tick();
  let current = await h.r.settle();
  assert.equal(current.status.tape.error, undefined);
  assert.equal(current.status.tape.origin, "sample");
  assert.equal(current.status.tape.syncedAt, undefined);
  assert.equal(current.status.orderbook.error, undefined);
  assert.match(current.status.candles.error, /응답이 늦어지고/);

  const Tape = load("DeskPanels.tsx", runtime(), {}).DeskTape;
  const html = (status: Value) => renderToStaticMarkup(createElement(Tape, {
    presentation: KR_PRESENTATION, status,
  }));
  assert.match(html({ phase: "pending" }), /새 체결 대기[\s\S]*장 마감 후에는 체결이 없을 수 있습니다/);
  assert.doesNotMatch(html({ phase: "pending" }), /연결 실패|불러오는 중|ds-skeleton/);

  h.streamHandlers.onDown("연결이 끊겼습니다");
  current = await h.r.settle();
  assert.match(current.status.tape.error, /연결이 끊겼습니다/);
  assert.match(html({ phase: "failed", reason: current.status.tape.error }), /연결 실패/);
  h.streamHandlers.onFrames([{ code: "005930", price: 100, tradeVolume: 1, tradeTime: "100001" }]);
  current = await h.r.settle();
  assert.equal(current.status.tape.origin, "live");
  assert.equal(current.status.tape.error, undefined);
  assert.equal(current.live.tape.length, 1);

  // 종목 전환은 이전 체결과 오류를 버리고 다시 대기한다.
  h.props.code = "000660";
  current = await h.r.settle();
  assert.equal(current.live.tape, null);
  assert.equal(current.status.tape.error, undefined);
});

test("LIVE3 UI2 N03: SOR preview failure and incomplete input no longer stay pending; a new input can resolve safely", async () => {
  const h = orderHarness("kr", true);
  await h.r.settle();
  const sor = (call: Value) => h.capability(call, {
    routing_mode: "sor_supported", capability_revision: "sor-fixture",
    broker_capabilities: { routing_mode: "sor_supported", requires_account_auth: true },
  });
  h.calls.capability.at(-1).resolve(sor(h.calls.capability.at(-1))); await h.r.settle();
  h.r.render().setQuantity("2"); await h.r.settle();
  assert.equal(h.r.render().transmissionVenue, "서버 확인 중");
  for (const fn of [...h.r.timers.values()]) fn();
  h.calls.preview.at(-1).reject(new Error("fixture preview failure")); await h.r.settle();
  if (process.env.UI2_ORDER_CAPTURE) {
    const { writeFileSync } = await import("node:fs");
    writeFileSync(process.env.UI2_ORDER_CAPTURE, renderToStaticMarkup(createElement(h.Panel, { presentation: KR_PRESENTATION, controller: h.r.render() })));
  }
  assert.equal(h.r.render().transmissionVenue, "거래소 확인 실패");
  assert.match(renderToStaticMarkup(createElement(h.Panel, { presentation: KR_PRESENTATION, controller: h.r.render() })), /주문 시 다시 확인합니다/);
  h.r.render().setQuantity("0"); await h.r.settle();
  assert.equal(h.r.render().transmissionVenue, "주문 정보 입력 필요");
  h.r.render().setQuantity("2"); await h.r.settle();
  for (const fn of [...h.r.timers.values()]) fn();
  const old = h.calls.preview.at(-1);
  h.r.render().setQuantity("3"); await h.r.settle();
  old.resolve({ resolved_venue: "NXT" }); await h.r.settle();
  assert.equal(h.r.render().transmissionVenue, "서버 확인 중");
  for (const fn of [...h.r.timers.values()]) fn();
  h.calls.preview.at(-1).resolve({ resolved_venue: "KRX" }); await h.r.settle();
  assert.equal(h.r.render().transmissionVenue, "KRX");
});


test("WTS-PREVIEW-ENTRY: entry and live price seeds do not preview until quantity or price input", async () => {
  const h = orderHarness("kr", true);
  const ready = async () => {
    await h.r.settle();
    const call = h.calls.capability.at(-1);
    call.resolve(h.capability(call, {
      routing_mode: "sor_supported", capability_revision: "entry-fixture",
      broker_capabilities: { routing_mode: "sor_supported", requires_account_auth: true },
    }));
    await h.r.settle();
  };
  const tick = async () => {
    for (const fn of [...h.r.timers.values()]) fn();
    await h.r.settle();
  };
  await ready(); await tick();
  h.props.lastPrice = 101; await h.r.settle(); await tick();
  assert.equal(h.calls.preview.length, 0, "default quantity and live prices are not user input");
  assert.equal(h.r.render().transmissionVenue, "주문 정보 입력 필요");
  h.r.render().setQuantity("2"); await h.r.settle(); await tick();
  assert.equal(h.calls.preview.length, 1);
  assert.equal(h.calls.preview[0].args[0].quantity, 2);
  const old = h.calls.preview[0];
  h.props.code = "000660"; await ready(); await tick();
  old.resolve({ resolved_venue: "NXT" }); await h.r.settle();
  assert.equal(h.calls.preview.length, 1, "a new symbol needs fresh user input");
  assert.equal(h.r.render().transmissionVenue, "주문 정보 입력 필요");
  h.r.render().setPrice("102"); await h.r.settle(); await tick();
  assert.equal(h.calls.preview.length, 2);
  assert.equal(h.calls.preview[1].args[0].stock_code, "000660");
  assert.equal(h.calls.preview[1].args[0].price, 102);
});


test("R3: pending history retries, survives entry deadline, then displays; selection cancels retry", async () => {
  const h = liveHarness(); await h.r.settle();
  h.calls.Candles.at(-1).reject(new HistoryBackfillPending(12));
  let current = await h.r.settle();
  assert.equal(current.status.candles.loading, true);
  assert.match(current.status.candles.loadingNote, /과거 봉 채우는 중.*12봉/);
  assert.equal(current.status.candles.error, undefined);
  assert.equal(current.overlay.candles, undefined);
  // Fire entry watchdog/retry, but not the new 60s total deadline.
  for (const [id, timer] of [...h.r.timers]) if ((h.r.timerDelays.get(id) ?? 0) < 30_000) timer();
  current = await h.r.settle();
  assert.equal(current.status.candles.error, undefined);
  assert.equal(h.calls.Candles.length, 2);
  h.calls.Candles.at(-1).resolve({overlay:{candles:bars(123),candleAxis:"J"}});
  current = await h.r.settle();
  assert.equal(current.status.candles.loading, undefined);
  assert.equal(current.overlay.candles[0].close, 123);
  h.props.timeframe = "60m"; await h.r.settle();
  h.calls.Candles.at(-1).reject(new HistoryBackfillPending()); await h.r.settle();
  h.props.code = "035420"; await h.r.settle();
  const count = h.calls.Candles.length;
  for (const timer of [...h.r.timers.values()]) timer();
  await h.r.settle();
  assert.equal(h.calls.Candles.length, count, "old selection retry must be cleared");
});


test("R4: initial minutes use the shared window; backfill stops at 60s, ignores late response, and manual retry recovers", async () => {
  const h = liveHarness(); await h.r.settle();
  h.props.timeframe = "60m"; await h.r.settle();
  assert.equal(h.calls.Candles.at(-1).ctx.candleLimit, 359);
  h.calls.Candles.at(-1).reject(new HistoryBackfillPending(6)); await h.r.settle();
  const retry = [...h.r.timers].find(([id]) => h.r.timerDelays.get(id) === 1000)!;
  retry[1](); await h.r.settle();
  const late = h.calls.Candles.at(-1);
  const deadline = [...h.r.timers].find(([id]) => (h.r.timerDelays.get(id) ?? 0) > 50_000)!;
  deadline[1](); let current = await h.r.settle();
  assert.match(current.status.candles.error, /60秒|60초/);
  assert.equal(current.status.candles.loading, undefined);
  const count = h.calls.Candles.length;
  retry[1](); late.resolve({overlay:{candles:bars(999)}});
  current = await h.r.settle();
  assert.equal(h.calls.Candles.length, count);
  assert.equal(current.overlay.candles, undefined);
  current.retryCandles(); await h.r.settle();
  assert.equal(h.calls.Candles.length, count + 1);
  h.calls.Candles.at(-1).resolve({overlay:{candles:bars(123),candleAxis:"J"}});
  current = await h.r.settle();
  assert.equal(current.overlay.candles[0].close, 123);
  h.props.timeframe = "3m"; await h.r.settle();
  assert.equal(h.calls.Candles.at(-1).ctx.candleLimit, 720);
});


test("ENDUSER2: both order panels hide mixed and unknown codes without changing block state", async () => {
  for (const market of ["kr", "us"]) {
    const h = await readyOrder(market);
    for (const reason of ["주문 차단: session_unavailable", "unknown_internal_reason", "주문 차단: future_block_code"]) {
      h.r.seedOrderError(reason);
      const c = h.r.render();
      const controller = { ...c, submitDisabledReason: reason,
        transmissionVenue: c.transmissionVenue,
        state: { ...c.state, buyableError: reason } };
      const html = renderToStaticMarkup(createElement(h.Panel, { presentation: KR_PRESENTATION, controller }));
      assert.doesNotMatch(html, /n18_|unknown_internal_reason|future_block_code/);
      assert.match(html, reason.includes("session_unavailable") ? /현재 거래 시간에는 주문할 수 없습니다/ : /주문 조건을 확인해 주세요/);
      assert.match(html, /disabled=""/);
      assert.equal(controller.submitDisabledReason, reason, "display translation never changes the blocking input");
    }
  }
});

test("ENDUSER2: today's read starts while independent chart acknowledgement is pending", async () => {
  for (const market of ["kr", "us"]) {
    const h = liveHarness(market);
    const pending = deferred(); let reads = 0;
    h.adapter.fetchIntraday = () => { reads++; return pending.promise; };
    h.props.tab = "intraday";
    await h.r.settle();
    assert.equal(reads, 1);
    assert.equal(h.calls.Candles.length, 1, "the independent chart read stays pending");
    pending.resolve({ overlay: { intraday: { points: [], vwap: null, prevClose: null, today: null } } });
    const current = await h.r.settle();
    assert.deepEqual(current.overlay.intraday.points, []);
    assert.notEqual(current.status.intraday.loading, true);
    assert.equal(current.status.intraday.origin, "live");
    assert.equal(current.status.intraday.error, undefined);
  }
});


test("ENDUSER2: capability block remains authoritative before any preview or send", async () => {
  const h = orderHarness();
  await h.r.settle();
  const reason = "session_unavailable";
  const request = h.calls.capability.at(-1);
  request.resolve(h.capability(request, { block_reason: reason }));
  await h.r.settle();
  assert.equal(h.r.render().submitDisabledReason, reason);
  await h.r.render().submit(); // mocked preview/order functions throw if reached
  const c = await h.r.settle();
  assert.equal(c.submitDisabledReason, reason);
  assert.equal(h.calls.preview.length, 0);
  assert.match(renderToStaticMarkup(createElement(h.Panel, { presentation: KR_PRESENTATION, controller: c })), /현재 거래 시간에는 주문할 수 없습니다/);
});

test("N32: domestic short codes preserve every character across watchlist storage and normalization", () => {
  assert.equal(normalizeDomesticStockCode("Q500001"), "");
  assert.equal(normalizeDomesticOrderCode("Q500001"), "Q500001");
  assert.equal(normalizeDomesticOrderCode("Q50-001"), "");
  const cases: [string, string][] = JSON.parse(readFileSync("../../contracts/domestic-stock-code-cases.json", "utf8"));
  for (const [input, expected] of cases) {
    assert.equal(normalizeDomesticStockCode(input), expected, input);
    const stored = normalizeDomesticStockCodeWithPrefix(input);
    assert.equal(stored, expected ? `A${expected}` : "", input);
    assert.equal(normalizeDomesticStockCode(stored), expected, input);
  }
});

for (const selected of ["0005D0", "005930"]) {
  test(`N32: domestic watchlist and order rows keep ${selected} through new, cancel, and modify requests`, async () => {
    const orderRow = {
      stock_code: `A${selected}`, order_no: "fixture-1", order_venue: "KRX",
      order_time: "10:00:01", order_price: 100, order_qty: 2, filled_qty: 0, unfilled_qty: 2,
      order_type: "매수", status: "pending",
    };
    const adapter = load("live/kr.ts", runtime(), {
      "@/lib/api/trend-recorder": {
        domesticWatchlistRevision,
        normalizeTrendEntries,
        getDomesticTrendWatchlist: async () => ({ data: { entries: [{ code: `A${selected}`, name: "합성 종목", exchange: "kospi", symbol_verified: true }] } }),
      },
      "@/lib/api/orders": {
        getPendingOrders: async () => ({ data: { orders: [orderRow] } }),
        getOrderHistory: async () => ({ data: { orders: [orderRow] } }),
      },
    }).krDeskLiveAdapter;
    const watchlist = await adapter.fetchWatchlist({});
    const orders = await adapter.fetchOrders({});
    const order = orders.overlay.orders[0];
    assert.equal(order.orderNo, "fixture-1");

    const sent: Value[] = [];
    const h = orderHarness("kr", true, async (request) => {
      sent.push(request);
      return { status: "success", success: true, dry_run: true };
    });
    h.props.code = watchlist.overlay.watchlist[0].code;
    await h.r.settle();
    h.calls.capability.at(-1).resolve(h.capability(h.calls.capability.at(-1))); await h.r.settle();
    h.calls.buyable.at(-1).resolve({ status: "success", data: { amount: 1000, quantity: 10 } });
    await h.r.settle(); h.r.render().setConfirmLive(true); await h.r.settle();

    const confirm = async (run: Promise<void>) => {
      h.calls.capability.at(-1).resolve(h.capability(h.calls.capability.at(-1))); await h.r.settle();
      const resolution = { capability_revision: "fixture", normalized_price: 100, resolved_venue: "KRX", capability: {} };
      const preview = h.calls.preview.at(-1);
      assert.ok(preview, h.r.render().state.error);
      preview.resolve(resolution); await h.r.settle();
      assert.ok(h.r.render().state.confirmation, h.r.render().state.error);
      h.r.render().confirmOrder(true); await h.r.settle();
      h.calls.preview.at(-1).resolve(resolution); await h.r.settle();
      await run;
    };
    await confirm(h.r.render().submit());
    // Cancellation and revision target the order row even after a different symbol is selected.
    h.props.code = "000050";
    await h.r.settle();
    h.calls.capability.at(-1).resolve(h.capability(h.calls.capability.at(-1))); await h.r.settle();
    h.r.render().setConfirmLive(true); await h.r.settle();
    await h.r.render().cancel(order);
    await confirm(h.r.render().modify(order, 1, 100));
    assert.deepEqual(sent.map((body) => [body.order_no, body.stock_code]), [
      [undefined, selected], ["fixture-1", selected], ["fixture-1", selected],
    ]);
    await h.r.render().cancel({ ...order, code: "00-050" });
    await h.r.render().modify({ ...order, code: undefined }, 1, 100);
    assert.equal(sent.length, 3);
    assert.equal(h.r.render().state.error, "원주문 종목코드 확인 실패");
  });
}

test("N32 R1: an unconfirmed saved row hides prices and cannot create an order; a verified row can", async () => {
  let entries = [
    { code: "A000050", name: "SOL 전고체배터리&실리콘음극재", exchange: "kospi", symbol_verified: false },
    { code: "A0005D0", name: "SOL 전고체배터리&실리콘음극재", exchange: "kospi", symbol_verified: true },
  ];
  const adapter = load("live/kr.ts", runtime(), {
    "@/lib/api/trend-recorder": {
      domesticWatchlistRevision,
      normalizeTrendEntries,
      getDomesticTrendWatchlist: async () => ({ data: { entries } }),
    },
  }).krDeskLiveAdapter;
  const watchlist = (await adapter.fetchWatchlist({})).overlay.watchlist.map((row: Value) => ({
    ...row, price: row.code === "000050" ? 987654 : 112233, rate: 3.25,
  }));
  const desk = controllerHarness("kr", watchlist, "000050");
  const selected = await desk.r.settle();
  const sidebar = renderToStaticMarkup(createElement(DeskWatchlistSidebar, {
    presentation: KR_PRESENTATION, selected: "000050", items: watchlist, onSelect() {},
  }));
  assert.match(sidebar, /data-desk-symbol="000050"[^>]*disabled=""/);
  assert.match(sidebar, /종목 확인 필요/);
  assert.doesNotMatch(sidebar, /987,654/);
  assert.match(sidebar, /112,233/);

  const sent: Value[] = [];
  const h = orderHarness("kr", true, async request => {
    sent.push(request);
    return { status: "success", dry_run: true };
  });
  Object.assign(h.props, selected.orderController, { lastPrice: 100, enabled: true, account: h.props.account });
  await h.r.settle();
  h.calls.capability.at(-1).resolve(h.capability(h.calls.capability.at(-1))); await h.r.settle();
  h.calls.buyable.at(-1).resolve({ status: "success", data: { amount: 1000, quantity: 10 } });
  await h.r.settle();
  h.r.render().setDryRun(true); await h.r.settle();
  assert.equal(h.r.render().submitDisabledReason, "종목 확인 필요");
  const ticket = renderToStaticMarkup(createElement(h.Panel, { presentation: KR_PRESENTATION, controller: h.r.render() }));
  assert.match(ticket, /종목 확인 필요/);
  assert.doesNotMatch(ticket, /주문 수량|주문 전송/);
  await h.r.render().submit();
  assert.equal(h.calls.preview.length, 0);
  assert.equal(sent.length, 0);

  desk.r.render().setSelected("0005D0");
  const verified = await desk.r.settle();
  Object.assign(h.props, verified.orderController, { lastPrice: 100, enabled: true, account: h.props.account });
  await h.r.settle();
  h.calls.capability.at(-1).resolve(h.capability(h.calls.capability.at(-1))); await h.r.settle();
  h.calls.buyable.at(-1).resolve({ status: "success", data: { amount: 1000, quantity: 10 } });
  await h.r.settle();
  h.r.render().setDryRun(true); await h.r.settle();
  assert.equal(h.r.render().submitDisabledReason, null);
  const pending = h.r.render().submit();
  h.calls.capability.at(-1).resolve(h.capability(h.calls.capability.at(-1))); await h.r.settle();
  h.calls.preview.at(-1).resolve({ capability_revision: "fixture", normalized_price: 100, resolved_venue: "KRX", capability: {} });
  await pending;
  assert.deepEqual(sent.map(request => request.stock_code), ["0005D0"]);

  entries = [{ code: "A000050", name: "경방", exchange: "kospi", symbol_verified: true }];
  const readded = await adapter.fetchWatchlist({});
  assert.equal(readded.overlay.watchlist[0].name, "경방");
  assert.equal(readded.overlay.watchlist[0].symbolUnconfirmed, false);
});

test("N32 R1: a watchlist row becoming unconfirmed after confirmation blocks transmission", async () => {
  const sent: Value[] = [];
  const h = orderHarness("kr", true, async request => {
    sent.push(request);
    return { status: "success", dry_run: true };
  });
  await h.r.settle();
  h.calls.capability.at(-1).resolve(h.capability(h.calls.capability.at(-1))); await h.r.settle();
  h.calls.buyable.at(-1).resolve({ status: "success", data: { amount: 1000, quantity: 10 } });
  await h.r.settle();
  h.r.render().setConfirmLive(true); await h.r.settle();
  const pending = h.r.render().submit();
  h.calls.capability.at(-1).resolve(h.capability(h.calls.capability.at(-1))); await h.r.settle();
  const resolution = { capability_revision: "fixture", normalized_price: 100, resolved_venue: "KRX", capability: {} };
  h.calls.preview.at(-1).resolve(resolution); await h.r.settle();
  assert.ok(h.r.render().state.confirmation);
  h.r.render().confirmOrder(true); await h.r.settle();
  assert.equal(h.calls.preview.length, 2);
  h.props.symbolUnconfirmed = true;
  await h.r.settle();
  h.calls.preview.at(-1).resolve(resolution);
  await pending;
  assert.equal(sent.length, 0);
  assert.equal(h.r.render().submitDisabledReason, "종목 확인 필요");
});

test("C1 거절의 증권사 코드와 사유는 국장·미장 공용 화면에 남고 배경 조회가 지우지 않는다", async () => {
  const codes = ["APBK0952", "1700", "01234", "investor-exchange-not-integrated"];
  for (const market of ["kr", "us"]) {
    const h = await readyOrder(market);
    const c = h.r.render();
    for (const broker_code of codes) {
      const message = formatMutationErrorMessage({ sent: true, outcome: "rejected", error_code: "upstream_rejected", broker_code, message: "증권사가 주문을 거절했습니다", retryable: false }, "주문 실패");
      const html = renderToStaticMarkup(createElement(h.Panel, { presentation: KR_PRESENTATION, controller: { ...c, state: { ...c.state, error: message } } }));
      assert.ok(html.includes(broker_code), `${market}: supplier rejection code disappeared`);
      assert.match(html, broker_code === "investor-exchange-not-integrated" ? /통합\(SOR\)으로 설정/ : /증권사가 주문을 거절/);
      assert.doesNotMatch(html, /주문이 접수되었습니다|결과 미확정 주문이 있습니다/);
    }
  }
  const failure = new ApiError(422, "증권사가 주문을 거절했습니다", { sent: true, outcome: "rejected", error_code: "upstream_rejected", broker_code: "investor-exchange-not-integrated", message: "증권사가 주문을 거절했습니다", retryable: false });
  const { h, run, key } = await failedMutation("submit", failure);
  try {
    await run;
    const original = h.r.render().state.error;
    assert.ok(original.includes("investor-exchange-not-integrated"));
    h.props.lastPrice = 101;
    await h.r.settle();
    assert.equal(h.r.render().state.error, original);
    h.calls.buyable.at(-1).reject(new Error("background-only read failure"));
    const refreshed = await h.r.settle();
    assert.equal(refreshed.state.error, original);
    const html = renderToStaticMarkup(createElement(h.Panel, { presentation: KR_PRESENTATION, controller: refreshed }));
    assert.match(html, /investor-exchange-not-integrated/);
    assert.match(html, /통합\(SOR\)으로 설정/);
    assert.equal(readOrderResultLock(key), 0);
  } finally { clearOrderResultLock(key, readOrderResultLock(key)); }
});

async function usRvsecnclHarness({
  provider,
  clockMs,
  buyable,
  dry = true,
}: {
  provider: "kis" | "ls" | "kiwoom" | "toss";
  clockMs: number;
  buyable?: () => Promise<Value>;
  dry?: boolean;
}) {
  const realNow = Date.now;
  const realFetch = globalThis.fetch;
  let fetchCalls = 0;
  Date.now = () => clockMs;
  globalThis.fetch = ((...args: Parameters<typeof fetch>) => {
    fetchCalls += 1;
    return realFetch(...args);
  }) as typeof fetch;

  try {
    const r = runtime();
    const broker = { provider, profile: "prod", selectionRevision: 0, hydrated: true, providerLabel: "합성", setProvider() {} };
    const auth = { authenticated: true, mode: "prod" };
    const calls: Record<string, Value[]> = { capability: [], preview: [], sent: [], clear: [] };
    const forbidden = () => { throw new Error("unexpected order API call"); };
    const props: Value = {
      market: "us",
      code: "AAPL",
      name: "Apple Inc",
      session: "regular",
      exchange: "NAS",
      lastPrice: 200,
      enabled: true,
      onRefresh() {},
      account: { accountNo: "1111222201", productCode: "01" },
    };
    const loaded = load("DeskTradePanel.tsx", r, {
      "@/hooks/useLiveOrders": { useLiveOrders: () => ({ enabled: true, message: null }) },
      "@/hooks": { useAuth: () => auth, useExecutionBroker: () => broker },
      "@/lib/api/order-resolution": {
        getOrderCapability: async (market: string, stockCode: string, action: string, opts: Value) => {
          calls.capability.push({ market, stockCode, action, opts });
          return {
            broker: opts.headers["X-Execution-Broker"],
            profile: opts.headers["X-Execution-Profile"],
            supported_order_types: ["limit"],
            stock_code: stockCode,
            action,
            routing_mode: "account_level",
            allowed_venues: [],
            default_venue: "",
            broker_capabilities: {
              routing_mode: "account_level",
              requires_account_auth: provider === "kis",
              overseas_reference: provider === "kis",
              overseas_session_field: false,
            },
          };
        },
        previewOrder: async (snapshot: Value, opts: Value) => {
          calls.preview.push({ snapshot, opts });
          return {
            capability_revision: "fixture-us-rev",
            normalized_price: snapshot.price,
            resolved_venue: "",
            resolved_order_type_code: "00",
            resolved_order_type_label: "지정가",
            blocked: false,
            capability: {},
          };
        },
      },
      "@/lib/api/orders": {
        executeOrder: async (request: Value, opts: Value) => {
          calls.sent.push({ op: "execute", request, opts });
          return { status: "success", dry_run: dry };
        },
        getOrderBuyable: buyable ?? (async () => ({ status: "success", data: { amount: 1000, quantity: 10 } })),
        cancelOrder: async (request: Value, opts: Value) => {
          calls.sent.push({ op: "cancel", request, opts });
          return { status: "success", success: true, dry_run: dry };
        },
        modifyOrder: async (request: Value, opts: Value) => {
          calls.sent.push({ op: "modify", request, opts });
          return { status: "success", success: true, dry_run: dry };
        },
        clearAccountCache: async () => { calls.clear.push(true); return { status: "success" }; },
      },
      "@/lib/api/overseas-market": {
        getOverseasSearchInfo: async () => ({ info: { daytimeTradingSupported: true } }),
        getOverseasHolidayCalendar: async () => ({ supported: true, markets: [{ productTypeCode: "512" }] }),
        getOverseasBrokerCapabilities: async () => ({ overseas: true, reservation: true, policy: { enabled: true } }),
      },
      "@/lib/order-confirmation": { resetOrderConfirmation() {}, orderConfirmationRevision: () => 0, canSkipOrderConfirmation: () => false },
    });

    r.mount(() => loaded.useDeskOrderController(props));
    await r.settle();
    r.render().setConfirmLive(true);
    await r.settle();
    const setupCapabilityCount = calls.capability.length;
    assert.equal(r.render().disabledReason, null, `${provider}: unexpected disabledReason`);

    // refreshAfterMutation 의 1.2초 대기 타이머를 즉시 만료시킨다.
    const tick = async () => {
      for (const [id, fn] of [...r.timers]) if (r.timerDelays.get(id) === 1_200) { r.timers.delete(id); fn(); }
      await r.settle();
    };
    const runCancel = async (order: Value) => {
      const pending = r.render().cancel(order);
      await r.settle();
      await tick();
      await pending;
    };
    const runModify = async (order: Value, qty: number, price: number) => {
      const pending = r.render().modify(order, qty, price);
      await r.settle();
      const confirmation = r.render().state.confirmation;
      if (confirmation) {
        r.render().confirmOrder(true);
        await r.settle();
      }
      await tick();
      await pending;
      return confirmation;
    };

    const runSubmit = async () => {
      const pending = r.render().submit();
      await r.settle();
      if (r.render().state.confirmation) {
        r.render().confirmOrder(true);
        await r.settle();
      }
      await tick();
      await pending;
    };

    const cleanup = () => {
      Date.now = realNow;
      globalThis.fetch = realFetch;
    };

    return {
      r,
      calls,
      setupCapabilityCount,
      getFetchCalls: () => fetchCalls,
      runModify,
      runSubmit,
      runCancel,
      cleanup,
    };
  } catch (error) {
    Date.now = realNow;
    globalThis.fetch = realFetch;
    throw error;
  }
}

test("L2 (1): US cancel binds original orderVenue and code across regular and daytime routes", async () => {
  const regularMs = Date.parse("2026-12-08T15:00:00Z"); // Tue 10:00 ET -> route "order"
  const daytimeMs = Date.parse("2026-12-08T02:00:00Z"); // Tue 11:00 KST -> route "daytime-order"
  const order = { orderNo: "1001", code: "IBM", orderVenue: "NYSE", openQty: 3, side: "매수" };

  for (const [clockMs, expectedRoute, expectedEndpoint] of [
    [regularMs, "order", "order"],
    [daytimeMs, "daytime-order", "daytime-order"],
  ] as const) {
    const h = await usRvsecnclHarness({ provider: "kis", clockMs });
    try {
      assert.equal(h.r.render().route, expectedRoute);
      await h.r.render().cancel(order);
      assert.equal(h.r.render().state.error, null);
      assert.equal(h.calls.sent.length, 1);
      assert.equal(h.calls.sent[0].request.route_kind, expectedEndpoint);
      assert.equal(h.calls.sent[0].request.venue, "NYSE");
      assert.equal(h.calls.sent[0].request.stock_code, "IBM");
      assert.equal(h.calls.sent[0].request.order_no, "1001");
      assert.equal(h.calls.sent[0].request.market, "us");
      assert.equal(h.calls.sent[0].request.qty, 3);
    } finally {
      h.cleanup();
    }
  }
});

test("L2 (2): US modify binds original orderVenue and code across regular and daytime routes", async () => {
  const regularMs = Date.parse("2026-12-08T15:00:00Z"); // Tue 10:00 ET -> route "order"
  const daytimeMs = Date.parse("2026-12-08T02:00:00Z"); // Tue 11:00 KST -> route "daytime-order"
  const order = { orderNo: "1001", code: "IBM", orderVenue: "NYSE", qty: 3, openQty: 3, side: "매수" };

  for (const [clockMs, expectedRoute, expectedEndpoint] of [
    [regularMs, "order", "order"],
    [daytimeMs, "daytime-order", "daytime-order"],
  ] as const) {
    const h = await usRvsecnclHarness({ provider: "kis", clockMs });
    try {
      assert.equal(h.r.render().route, expectedRoute);
      const confirmation = await h.runModify(order, 2, 185.5);
      assert.equal(h.r.render().state.error, null);
      assert.ok(confirmation, "modify confirmation modal must open");
      assert.equal(confirmation.code, "IBM");
      assert.equal(confirmation.resolution.resolved_venue, "NYSE");
      assert.ok(h.calls.preview.length >= 1);
      for (const call of h.calls.preview) {
        assert.equal(call.snapshot.stock_code, "IBM");
        assert.equal(call.snapshot.requested_venue, undefined);
      }
      assert.equal(h.calls.sent.length, 1);
      assert.equal(h.calls.sent[0].request.route_kind, expectedEndpoint);
      assert.equal(h.calls.sent[0].request.venue, "NYSE");
      assert.equal(h.calls.sent[0].request.stock_code, "IBM");
      assert.equal(h.calls.sent[0].request.order_no, "1001");
      assert.equal(h.calls.sent[0].request.market, "us");
      assert.equal(h.calls.sent[0].request.capability_revision, "fixture-us-rev");
    } finally {
      h.cleanup();
    }
  }
});

test("L2 (3): US cancel/modify blocks unknown orderVenue for KIS/LS/Kiwoom with zero requests", async () => {
  const regularMs = Date.parse("2026-12-08T15:00:00Z");
  for (const provider of ["kis", "ls", "kiwoom"] as const) {
    const h = await usRvsecnclHarness({ provider, clockMs: regularMs });
    try {
      for (const orderVenue of [undefined, "", "%", "UNKNOWN"]) {
        const order = { orderNo: "1002", code: "IBM", orderVenue, openQty: 1, side: "매수" };
        await h.r.render().cancel(order);
        assert.equal(h.r.render().state.error, "원주문 거래소 확인 실패", `${provider} cancel ${String(orderVenue)}`);
        await h.runModify(order, 1, 180);
        assert.equal(h.r.render().state.error, "원주문 거래소 확인 실패", `${provider} modify ${String(orderVenue)}`);
      }
      assert.equal(h.calls.capability.length, h.setupCapabilityCount, `${provider}: getOrderCapability must not be called`);
      assert.equal(h.calls.preview.length, 0, `${provider}: previewOrder must not be called`);
      assert.equal(h.calls.sent.length, 0, `${provider}: rvsecncl must not be called`);
      assert.equal(h.getFetchCalls(), 0, `${provider}: fetch must not be called`);
    } finally {
      h.cleanup();
    }
  }
});

test("L2 (4): US cancel/modify blocks missing order.code with zero requests and never falls back to open symbol", async () => {
  const regularMs = Date.parse("2026-12-08T15:00:00Z");
  for (const provider of ["kis", "toss"] as const) {
    const h = await usRvsecnclHarness({ provider, clockMs: regularMs });
    try {
      for (const code of [undefined, "", "   "]) {
        const order = { orderNo: "1003", code, orderVenue: "NYSE", openQty: 1, side: "매수" };
        await h.r.render().cancel(order);
        assert.equal(h.r.render().state.error, "원주문 종목코드 확인 실패", `${provider} cancel ${String(code)}`);
        await h.runModify(order, 1, 180);
        assert.equal(h.r.render().state.error, "원주문 종목코드 확인 실패", `${provider} modify ${String(code)}`);
      }
      assert.equal(h.calls.capability.length, h.setupCapabilityCount);
      assert.equal(h.calls.preview.length, 0);
      assert.equal(h.calls.sent.length, 0);
      assert.equal(h.getFetchCalls(), 0);
    } finally {
      h.cleanup();
    }
  }
});

test("L2 (5): Toss US cancel/modify keeps empty orderVenue allowed while binding original order code", async () => {
  const regularMs = Date.parse("2026-12-08T15:00:00Z");
  const h = await usRvsecnclHarness({ provider: "toss", clockMs: regularMs });
  try {
    const order = { orderNo: "1004", code: " ibm ", orderVenue: "", openQty: 2, side: "매도" };
    await h.r.render().cancel(order);
    assert.equal(h.r.render().state.error, null);
    assert.equal(h.calls.sent.length, 1);
    assert.equal(h.calls.sent[0].request.stock_code, "IBM");
    assert.equal(h.calls.sent[0].request.venue, "");

    await h.runModify({ ...order, orderVenue: undefined }, 2, 190.25);
    assert.equal(h.r.render().state.error, null);
    assert.equal(h.calls.sent.length, 2);
    assert.equal(h.calls.sent[1].request.stock_code, "IBM");
    assert.equal(h.calls.sent[1].request.venue, "");
    assert.equal(h.calls.preview.at(-1).snapshot.stock_code, "IBM");
  } finally {
    h.cleanup();
  }
});

const DESK_SRC = path.resolve("src/components/markets/shared/desk/DeskTradePanel.tsx");

test("CM-01 조각 2: DeskTradePanel 은 미장 전용 생성 클라이언트·KIS 원시 필드를 쓰지 않는다", () => {
  const source = readFileSync(DESK_SRC, "utf8");
  for (const needle of ["overseasStockOrder", "getOverseasBuyableInfo", "CANO", "ACNT_PRDT_CD", "OVRS_EXCG_CD", "ORD_DVSN", "RVSE_CNCL_DVSN_CD", "FT_ORD_QTY", "FT_ORD_UNPR3", "ORD_SVR_DVSN_CD", "CTAC_TLNO", "MGCO_APTM_ODNO"]) {
    assert.equal(source.includes(needle), false, needle);
  }
});

test("CM-01 조각 2: 미장 신규·취소·정정은 공용 API 로 market/venue/route_kind/capability_revision 을 보내고 비점검 성공 시 계좌 캐시를 지운다", async () => {
  for (const [clockMs, route] of [[Date.parse("2026-12-08T15:00:00Z"), "order"], [Date.parse("2026-12-08T02:00:00Z"), "daytime-order"]] as const) {
    const h = await usRvsecnclHarness({ provider: "kis", clockMs, dry: false });
    try {
      await h.runSubmit();
      assert.equal(h.r.render().state.error, null);
      const [sent] = h.calls.sent;
      assert.equal(sent.op, "execute");
      assert.equal(sent.request.market, "us");
      assert.equal(sent.request.venue, "NASD");
      assert.equal(sent.request.route_kind, route);
      assert.equal(sent.request.capability_revision, "fixture-us-rev");
      assert.equal(h.calls.clear.length, 1);

      const order = { orderNo: "2001", code: "IBM", orderVenue: "NYSE", qty: 3, openQty: 3, side: "매수" };
      await h.runCancel(order);
      assert.equal(h.calls.sent[1].op, "cancel");
      assert.equal(h.calls.sent[1].request.market, "us");
      assert.equal(h.calls.sent[1].request.route_kind, route);
      assert.equal(h.calls.clear.length, 2);
      await h.runModify(order, 2, 185.5);
      const modify = h.calls.sent[2];
      assert.equal(modify.op, "modify");
      assert.equal(modify.request.market, "us");
      assert.equal(modify.request.venue, "NYSE");
      assert.equal(modify.request.route_kind, route);
      assert.equal(modify.request.capability_revision, "fixture-us-rev");
      assert.equal(h.calls.clear.length, 3);
    } finally { h.cleanup(); }
  }
});

test("CM-01 조각 2: 점검(dry-run) 성공은 계좌 캐시를 지우지 않는다", async () => {
  const h = await usRvsecnclHarness({ provider: "kis", clockMs: Date.parse("2026-12-08T15:00:00Z"), dry: true });
  try {
    await h.runSubmit();
    assert.equal(h.calls.sent.length, 1);
    assert.equal(h.calls.clear.length, 0);
  } finally { h.cleanup(); }
});

test("CM-01 조각 2 #48: 미장 키움·토스 취소는 미상 잔량을 0 이나 원주문량으로 채우지 않는다", async () => {
  for (const provider of ["kiwoom", "toss"] as const) {
    const h = await usRvsecnclHarness({ provider, clockMs: Date.parse("2026-12-08T15:00:00Z") });
    try {
      await h.r.render().cancel({ orderNo: "3001", code: "IBM", orderVenue: provider === "toss" ? "" : "NYSE", qty: 5, side: "매수" });
      const cancel = h.calls.sent.find((call: Value) => call.op === "cancel");
      assert.ok(cancel, `${provider}: cancel must be sent`);
      assert.equal(cancel.request.qty, undefined, provider);
    } finally { h.cleanup(); }
  }
});

async function usBuyableCase(response: Value) {
  const h = await usRvsecnclHarness({ provider: "kis", clockMs: Date.parse("2026-12-08T15:00:00Z"), buyable: async () => response });
  h.r.render().setConfirmLive(true);
  await h.r.settle();
  return h;
}

test("CM-01 조각 2 Q5: 미장 매수가능도 estimated·unavailable·stale 계약을 국장과 같이 따른다", async () => {
  let h = await usBuyableCase({ status: "success", data: { amount: 100, quantity: 2, quantity_state: "estimated" } });
  try {
    const c = h.r.render();
    assert.equal(c.state.buyable.estimated, true);
    assert.equal(c.state.buyable.quantity, 2);
  } finally { h.cleanup(); }

  h = await usBuyableCase({ status: "success", data: { amount: null, quantity: null, quantity_state: "unavailable" } });
  try {
    const c = h.r.render();
    assert.equal(c.state.buyable.quantity, null);
    assert.equal(c.quantityPending, true);
    // 국장 3aaae531 계약과 같다: 계산 불가는 0 으로 확정하지 않고 상한 없이 증권사 판정에 맡긴다.
    assert.equal(c.submitDisabledReason, null);
  } finally { h.cleanup(); }

  h = await usBuyableCase({ status: "error", stale: true, stale_reason: "upstream", data: { amount: 500, quantity: 7 } });
  try {
    const c = h.r.render();
    assert.equal(c.state.buyable.staleReason, "upstream");
    assert.equal(c.quantityPending, true);
    assert.equal(c.maxQuantity, 7);
  } finally { h.cleanup(); }
});

test("CM-01 조각 2: getOrderBuyable 은 502 stale+data 만 돌려주고 stale 아닌 502 는 던진다", async (t) => {
  t.after(() => endWebSession("logout"));
  const reply = (payload: Value) => t.mock.method(globalThis, "fetch", async (input: string) => input === "/auth/status" ? Response.json({ configured: true, authenticated: true }) : new Response(JSON.stringify(payload), { status: 502, headers: { "content-type": "application/json" } }));
  reply({ status: "error", stale: true, stale_reason: "late", data: { stock_code: "AAPL", price: 1, amount: 5, quantity: 3 } });
  await checkWebSession();
  const stale = await getOrderBuyable({ market: "us", stockCode: "AAPL", price: 1, exchange: "NASD" });
  assert.equal(stale.stale, true);
  assert.equal(stale.data?.quantity, 3);
  (globalThis.fetch as Value).mock.restore();
  reply({ status: "error", message: "boom" });
  await assert.rejects(getOrderBuyable({ market: "kr", stockCode: "005930" }), ApiError);
});
