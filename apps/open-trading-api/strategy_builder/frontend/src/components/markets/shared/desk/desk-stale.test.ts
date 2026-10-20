import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import path from "node:path";
import test from "node:test";
import ts from "typescript";
import { KR_RULES, US_RULES } from "./live/market-rules";
import { buildEmptyDeskLiveStatus } from "./live/types";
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
  const effects = new Map<number, { fn: () => Value; deps: Value[] }>();
  const timers = new Map<number, () => void>();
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
    useEffect: (fn: Value, deps: Value[]) => {
      const i = cursor++;
      if (!slots[i] || !same(slots[i].deps, deps)) effects.set(i, { fn, deps });
    },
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
    setTimeout: (fn: () => void) => { timers.set(++timerId, fn); return timerId; },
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
  const flush = () => {
    const pending = [...effects]; effects.clear();
    for (const [i] of pending) slots[i]?.cleanup?.();
    for (const [i, effect] of pending) slots[i] = { deps: effect.deps, cleanup: effect.fn() };
  };
  return {
    react, surface, render, flush, timers,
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
function orderHarness(market = "kr") {
  const r = runtime();
  const broker = { provider: "ls", profile: "prod", selectionRevision: 0, hydrated: true, providerLabel: "합성", setProvider() {} };
  const auth = { authenticated: true, mode: "prod" };
  const calls: Record<string, Value[]> = { capability: [], buyable: [], reference: [], calendar: [] };
  const read = (kind: string) => (...args: Value[]) => {
    const response = deferred(); calls[kind].push({ args, ...response }); return response.promise;
  };
  const forbidden = () => { throw new Error("order API must not be called"); };
  const props = { market, code: market === "kr" ? "005930" : "AAPL", name: "합성 종목", session: market === "kr" ? "UN" : "regular", exchange: "NAS", lastPrice: 100, enabled: true, onRefresh() {}, account: { accountNo: "fixture-account-a", productCode: "fixture" } };
  const hook = load("DeskTradePanel.tsx", r, {
    "@/hooks": { useAuth: () => auth, useExecutionBroker: () => broker },
    "@/lib/api/order-resolution": { getOrderCapability: read("capability"), previewOrder: forbidden },
    "@/lib/api/orders": { cancelOrder: forbidden, executeOrder: forbidden, modifyOrder: forbidden, clearAccountCache: forbidden },
    "@/lib/api/generated/overseasStockOrder": new Proxy({}, { get: () => forbidden }),
    "@/lib/api/account": { getBuyableAmount: read("buyable") },
    "@/lib/api/overseas-market": {
      getOverseasBuyableInfo: read("buyable"), getOverseasSearchInfo: read("reference"), getOverseasHolidayCalendar: read("calendar"),
      getOverseasBrokerCapabilities: async () => ({ overseas: true, reservation: true, policy: { enabled: true } }),
    },
    "@/lib/order-confirmation": { resetOrderConfirmation() {}, orderConfirmationRevision: () => 0 },
  }).useDeskOrderController;
  const capability = (call: Value, extra = {}) => ({
    broker: call.args[3].headers["X-Execution-Broker"], profile: call.args[3].headers["X-Execution-Profile"],
    stock_code: call.args[1], action: call.args[2], routing_mode: "explicit_exchange", allowed_venues: ["KRX", "NXT"], default_venue: "KRX",
    broker_capabilities: { routing_mode: "explicit_exchange", requires_account_auth: true, overseas_reference: true }, ...extra,
  });
  r.mount(() => hook(props));
  return { r, broker, auth, calls, props, capability };
}
async function readyOrder(market = "kr") {
  const h = orderHarness(market);
  await h.r.settle();
  h.calls.capability.at(-1).resolve(h.capability(h.calls.capability.at(-1)));
  await h.r.settle();
  h.calls.buyable.at(-1).resolve(market === "kr" ? { status: "success", data: { amount: 1000, quantity: 10 } } : { orderableAmount: 1000, maxOrderQty: 10 });
  await h.r.settle();
  return h;
}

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
  assert.notEqual(current.submitDisabledReason, "매수 가능 수량을 초과했습니다");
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

test("7: US reference notes are scoped to exchange and execution account, including late replies", async () => {
  const h = await readyOrder("us");
  h.calls.reference.at(-1).resolve({ info: {}, message: "OLD NOTE" });
  h.calls.calendar.at(-1).resolve({ supported: false });
  await h.r.settle(); assert.equal(h.r.render().state.usReference.note, "OLD NOTE");
  h.props.exchange = "NYS";
  assert.equal(h.r.render().state.usReference, null);
  await h.r.settle();
  const oldInfo = h.calls.reference.at(-1), oldCalendar = h.calls.calendar.at(-1);
  h.props.exchange = "AMS"; await h.r.settle();
  oldInfo.resolve({ info: {}, message: "LATE OLD NOTE" }); oldCalendar.resolve({ supported: false });
  await h.r.settle(); assert.equal(h.r.render().state.usReference, null);
  h.calls.reference.at(-1).resolve({ info: {}, message: "NEW NOTE" });
  h.calls.calendar.at(-1).resolve({ supported: false });
  await h.r.settle(); assert.equal(h.r.render().state.usReference.note, "NEW NOTE");
  h.broker.selectionRevision++;
  assert.equal(h.r.render().state.usReference, null);
});

function liveHarness(market = "kr") {
  const r = runtime();
  const broker = { provider: "ls", profile: "prod", selectionRevision: 0, hydrated: true };
  const calls: Record<string, Value[]> = {};
  const adapter: Value = { market, rules: market === "kr" ? KR_RULES : US_RULES, intervals: {}, normalizeCode: (s: string) => s };
  for (const name of ["Account", "Orders", "Candles", "Technical", "Flow", "Orderbook"]) {
    calls[name] = [];
    adapter[`fetch${name}`] = (ctx: Value) => { const response = deferred(); calls[name].push({ ctx, ...response }); return response.promise; };
  }
  const props = { market, code: market === "kr" ? "005930" : "AAPL", session: market === "kr" ? "J" : "regular", timeframe: "D", enabled: true, viewportMode: "desktop" };
  const hook = load("live/useDeskLiveData.ts", r, {
    "@/hooks": { useAuth: () => ({ authenticated: true, mode: "prod", hts_id: "fixture" }), useExecutionBroker: () => broker },
    "./registry": { deskLiveAdapterFor: () => adapter },
    "./useQuoteOnlyStream": { useQuoteOnlyStream: () => ({ byCode: {}, lastFrameAt: 0, error: null }) },
    "./request-timeout": { DESK_HTTP_TIMEOUT_MS: 12000, withDeskRequestTimeout: (signal: Value, read: Value) => read(signal) },
    "@/lib/api/market": { MINUTE_CANDLES_DEEP_LIMIT: 20000, fetchRealtimeFeedStatus: () => { throw new Error("unexpected request"); } },
  }).useDeskLiveData;
  r.mount(() => hook(props));
  return { r, calls, props, broker };
}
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
  const h = liveHarness(); await h.r.settle();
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

function controllerHarness() {
  const r = runtime(), requests: Value[] = [];
  const data = {
    overlay: { watchlist: [{ code: "AAPL", exchange: "NAS" }, { code: "IBM", exchange: "NYS" }, { code: "SPY", exchange: "AMS" }] },
    status: buildEmptyDeskLiveStatus(), live: { byCode: {}, sparkByCode: {}, sparkTimesByCode: {} },
  };
  const hook = load("useDeskController.ts", r, {
    "./live/registry": { deskLiveAdapterFor: () => ({ rules: US_RULES }) },
    "@/lib/api/session-authority": {
      SessionAuthorityLifetime: class {
        reset() {} value() { return { state: "unavailable", reason: "fixture" }; }
        refresh(exchange: string) { const response = deferred(); requests.push({ exchange, ...response }); return response.promise; }
      }, sessionAuthorityRefreshDue: () => false,
    },
    "./live": { DESK_LIVE_DOMAIN_LABELS: {}, useDeskLiveData: () => data },
    "./DeskTradePanel": { useDeskOrderController: (props: Value) => props },
  }).useDeskController;
  r.mount(() => hook("us"));
  const result = (exchange: string) => ({ state: "available", expiresMono: 999, authority: { exchange, state: "open", active_session: "regular", as_of: 1, authority_generation: exchange } });
  return { r, requests, result };
}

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

test("additional: clearing account orders closes amendment input even if the next account has the same order number", () => {
  const r = runtime();
  const exported = load("DeskFeaturePanels.tsx", r, {}).DeskOrderActivityPanel;
  const component = exported.type ?? exported;
  const props: Value = { presentation: KR_PRESENTATION,
    orders: [{ orderNo: "same-id", openQty: 10, price: 100, qty: 10, status: "접수" }], meta: {},
    onModify: () => { throw new Error("order API must not be called"); } };
  const nodes = (node: Value): Value[] => !node || typeof node !== "object" ? []
    : Array.isArray(node) ? node.flatMap(nodes) : [node, ...nodes(node.props?.children)];
  const button = (label: string) => nodes(r.render()).find(node => node.type === "button" && node.props.children === label);
  const quantity = () => nodes(r.render()).find(node => node.props?.label === "정정 수량");
  r.mount(() => component(props));
  button("정정").props.onClick(); assert.equal(quantity().props.value, "10");
  props.orders = undefined; r.render();
  props.orders = [{ orderNo: "same-id", openQty: 2, price: 200, qty: 2, status: "접수" }];
  assert.equal(quantity(), undefined);
  button("정정").props.onClick(); assert.equal(quantity().props.value, "2");
});

test("additional: quote snapshot is empty on the first render of a new axis; old stream callback cannot overwrite it", async () => {
  const r = runtime(), requests: Value[] = [], streams: Value[] = [];
  const hook = load("live/useQuoteOnlyStream.ts", r, {
    "@/lib/api/market": { getLastKnownPrices: () => { const request = deferred(); requests.push(request); return request.promise; } },
  }).useQuoteOnlyStream;
  const props = { market: "kr", session: "J", codes: ["005930"], enabled: true,
    openStream: (_ctx: Value, frames: Value) => { streams.push(frames); return () => {}; } };
  r.mount(() => hook(props)); await r.settle();
  const frame = (axis: string, price: number) => ({ code: "005930", axis, price, ts: 1, tradingDate: "2026-10-20" });
  streams.at(-1)([frame("J", 100)], "fixture"); assert.equal(r.render().byCode["005930"].price, 100);
  const old = streams.at(-1);
  props.session = "NX"; assert.deepEqual(r.render().byCode, {});
  await r.settle(); old([frame("J", 999)], "late"); assert.deepEqual(r.render().byCode, {});
  streams.at(-1)([frame("NX", 200)], "fixture"); assert.equal(r.render().byCode["005930"].price, 200);
});
