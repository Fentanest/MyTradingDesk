import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import path from "node:path";
import test from "node:test";
import ts from "typescript";
import { preserveValidWatchlistQuotes } from "./useDeskLiveData";
import {
  QUOTE_PENDING_CLOSE_MAX_RETRIES,
  QUOTE_PENDING_CLOSE_RETRY_MS,
  createQuoteOnlyStore,
} from "./useQuoteOnlyStream";
import { deskSummary } from "../desk-summary";
import type { DeskLiveQuoteSnapshot } from "./types";
import { usDeskLiveAdapter } from "./us";

// ── P1-1: invalid KR axis quote responses never erase valid last values ──────

test("P1-1 invalid/null watchlist poll preserves valid same-axis price and rate", () => {
  const previous = [{
    code: "000660", name: "SK하이닉스", exchange: "kospi", price: 1_224_000, rate: -1.61,
    quoteDisplayOnly: false, quoteValidatedAt: 10,
  }];
  const merged = preserveValidWatchlistQuotes([
    { code: "000660", name: "SK하이닉스", exchange: "kospi", price: null, rate: null },
    { code: "005930", name: "삼성전자", exchange: "kospi", price: 71_000, rate: 0.5 },
  ], previous)!;
  assert.equal(merged[0].price, 1_224_000);
  assert.equal(merged[0].rate, -1.61);
  assert.equal(merged[0].quoteValidatedAt, 10);
  assert.equal(merged[1].price, 71_000);
  assert.equal(merged[1].rate, 0.5);
  // valid incoming quote always wins
  const updated = preserveValidWatchlistQuotes([
    { code: "000660", name: "SK하이닉스", exchange: "kospi", price: 1_230_000, rate: 0.49 },
  ], previous)!;
  assert.equal(updated[0].price, 1_230_000);
});

test("P1-1 zero/NaN/present-false quote responses cannot overwrite last close in quote-only store", () => {
  const store = createQuoteOnlyStore();
  const key = "kr:UN:open::000660";
  store.reset(key);
  const valid: DeskLiveQuoteSnapshot = {
    kind: "snapshot", code: "000660", price: 1_224_000, change: null, changeRate: -1.61,
    open: null, high: null, low: null, volume: null, strength: null, tradeTime: "", ts: 0,
    axis: "UN", tradingDate: "2026-12-18", source: "feed_snapshot", priceDate: "2026-12-18",
    quotedAt: null, observedAt: null, staleReason: "", durableAt: null,
  };
  assert.equal(store.applySnapshots([valid], "UN", "closed", key), 1);
  const invalid = { ...valid, price: 0, source: "ls-redis" };
  assert.equal(store.applySnapshots([invalid], "UN", "closed", key), 0);
  assert.equal(store.getSnapshot().byCode["000660"]?.price, 1_224_000);
  assert.equal(store.getSnapshot().displayByCode?.["000660"]?.price, 1_224_000);
  const nan = { ...valid, price: Number.NaN };
  assert.equal(store.applySnapshots([nan], "UN", "closed", key), 0);
  assert.equal(store.getSnapshot().byCode["000660"]?.price, 1_224_000);
  const frame = { code: "000660", price: 0, change: 0, changeRate: 0, tradeVolume: 0, accVolume: 0, open: null, high: null, low: null, strength: null, tradeTime: "", ts: 1, axis: "UN" as const, tradeTs: 1, tradingDate: "2026-12-18", priceBasis: null };
  assert.equal(store.apply([frame], "UN", "closed", 1).length, 0);
  assert.equal(store.getSnapshot().byCode["000660"]?.price, 1_224_000);
});

// ── small hook runtime for useQuoteOnlyStream lifecycle/retry tests ──────────

type Value = any; // eslint-disable-line @typescript-eslint/no-explicit-any

function runtime() {
  const slots: Value[] = [];
  const effects = new Map<number, { fn: () => Value; deps: Value[] }>();
  const effectDeps = new Map<number, Value[]>();
  const cleanups = new Map<number, () => void>();
  const timers = new Map<number, { kind: "timeout" | "interval"; fn: () => void; delay: number }>();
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
  const scheduleEffect = (fn: () => Value, deps: Value[]) => {
    const i = cursor++;
    const prev = effectDeps.get(i);
    if (!prev || !same(prev, deps)) effects.set(i, { fn, deps });
  };
  const react = {
    useState: state,
    useRef: (initial: Value) => { const i = cursor++; return slots[i] ??= { current: initial }; },
    useMemo: (fn: Value, deps: Value[]) => {
      const i = cursor++;
      if (!slots[i] || !same(slots[i].deps, deps)) slots[i] = { value: fn(), deps };
      return slots[i].value;
    },
    useCallback: (fn: Value, deps: Value[]) => react.useMemo(() => fn, deps),
    useEffect: (fn: Value, deps: Value[]) => scheduleEffect(fn, deps),
    useLayoutEffect: (fn: Value, deps: Value[]) => scheduleEffect(fn, deps),
    useSyncExternalStore: (_subscribe: Value, read: Value) => { cursor++; return read(); },
  };
  const surface = {
    visibilityState: "visible",
    setInterval: (fn: () => void, delay: number) => { const id = ++timerId; timers.set(id, { kind: "interval", fn, delay }); return id; },
    setTimeout: (fn: () => void, delay: number) => { const id = ++timerId; timers.set(id, { kind: "timeout", fn, delay }); return id; },
    clearInterval: (id: number) => timers.delete(id),
    clearTimeout: (id: number) => timers.delete(id),
    addEventListener() {},
    removeEventListener() {},
  };
  const render = () => {
    for (let i = 0; i < 30; i++) {
      cursor = 0; dirty = false; output = component();
      if (!dirty) return output;
    }
    throw new Error("render did not settle");
  };
  const flush = () => {
    for (const [i, effect] of [...effects]) {
      effects.delete(i);
      cleanups.get(i)?.();
      cleanups.delete(i);
      effectDeps.set(i, effect.deps);
      const cleanup = effect.fn();
      if (typeof cleanup === "function") cleanups.set(i, cleanup);
    }
  };
  const settle = async (steps = 8) => {
    for (let i = 0; i < steps; i++) {
      render(); flush();
      await new Promise<void>((resolve) => setImmediate(resolve));
    }
    return render();
  };
  return {
    react, surface, render, settle,
    timers,
    mount: (fn: () => Value) => { component = fn; return render(); },
    fireTimeoutsAt(delay: number) {
      let fired = 0;
      for (const [id, timer] of [...timers]) {
        if (timer.kind === "timeout" && timer.delay === delay) {
          timers.delete(id); timer.fn(); fired += 1;
        }
      }
      return fired;
    },
    fireIntervalsAt(delay: number) {
      let fired = 0;
      for (const timer of [...timers.values()]) {
        if (timer.kind === "interval" && timer.delay === delay) { timer.fn(); fired += 1; }
      }
      return fired;
    },
    timeoutCount(delay: number) {
      return [...timers.values()].filter(timer => timer.kind === "timeout" && timer.delay === delay).length;
    },
  };
}

function loadQuoteHook(r: ReturnType<typeof runtime>, mocks: Record<string, Value>) {
  const original = path.resolve("src/components/markets/shared/desk/live/useQuoteOnlyStream.ts");
  const js = ts.transpileModule(readFileSync(original, "utf8"), {
    compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.ReactJSX },
  }).outputText;
  const require = createRequire(original);
  const exports = {};
  new Function("require", "exports", "window", "document", js)(
    (name: string) => name === "react"
      ? { ...require("react"), ...r.react }
      : name in mocks ? mocks[name] : require(name),
    exports, r.surface, r.surface,
  );
  return exports as Value;
}

function deferred<T = Value>() {
  let resolve!: (value: T) => void;
  let reject!: (reason?: unknown) => void;
  const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}

const validRow = (price = 71_000) => ({
  kind: "snapshot", market: "kr", symbol: "005930", quote_axis: "unified",
  price, source: "daily_close", price_date: "2026-12-18", quoted_at: null,
  observed_at: null, stale_reason: "official_daily_close", durable_at: null,
});
const pendingRow = () => ({
  kind: "snapshot", market: "kr", symbol: "005930", quote_axis: "unified",
  price: null, source: "unavailable", price_date: "", quoted_at: null,
  observed_at: null, stale_reason: "regular_close_pending",
  daily_close_reason: "regular_close_pending", durable_at: null,
});

// ── P1-3: bootstrap visibility + timeframe/selection stability ───────────────

test("P1-3 timeframe/selectedCode switches do not abort bootstrap or the live stream; bootstrapping clears on completion", async () => {
  const r = runtime();
  const requests: Array<{ args: Value[]; deferred: ReturnType<typeof deferred> }> = [];
  const hook = loadQuoteHook(r, {
    "@/lib/api/market": {
      getLastKnownPrices: (...args: Value[]) => {
        const request = deferred();
        requests.push({ args, deferred: request });
        return request.promise;
      },
    },
    "@/lib/api/client": {
      screenText: (text: string, fallback: string) => text || fallback,
      screenErrorMessage: (error: unknown, fallback: string) => {
        const text = error instanceof Error ? error.message : "";
        return text || fallback;
      },
    },
  }).useQuoteOnlyStream;
  let opened = 0, closed = 0;
  const props: Value = {
    market: "kr", session: "UN", codes: ["005930", "000660"], selectedCode: "005930",
    timeframe: "1m", enabled: true, openStream: () => { opened += 1; return () => { closed += 1; }; },
  };
  r.mount(() => hook(props));
  await r.settle();
  assert.equal(opened, 1);
  assert.equal(requests.length, 1, "stored_only bootstrap starts first");
  assert.equal(r.render().bootstrapping, true);

  props.timeframe = "D";
  r.render(); await r.settle();
  props.selectedCode = "000660";
  r.render(); await r.settle();
  assert.equal(opened, 1, "timeframe/selection changes must not reopen live stream");
  assert.equal(closed, 0);
  assert.equal(requests.length, 1, "bootstrap is not restarted by unrelated context");

  requests[0].deferred.resolve({ source: "ls-last-known", market: "kr", quote_axis: "unified", quotes: [validRow(71_000)] });
  await r.settle();
  assert.equal(requests.length, 2, "canonical lookup follows stored_only");
  assert.equal(r.render().bootstrapping, true, "still bootstrapping while canonical lookup is pending");
  requests[1].deferred.resolve({ source: "ls-last-known", market: "kr", quote_axis: "unified", quotes: [validRow(71_000)], requested_codes: ["005930", "000660"] });
  await r.settle();
  assert.equal(r.render().bootstrapping, false);
  assert.equal(r.render().byCode["005930"].price, 71_000);
});

// ── P1-1: regular_close_pending short finite recheck ────────────────────────

test("P1-1 regular_close_pending rechecks at 2.5s up to 3 times, then returns to the 30s cadence", async () => {
  const r = runtime();
  let pending = true;
  let calls = 0;
  const hook = loadQuoteHook(r, {
    "@/lib/api/market": {
      getLastKnownPrices: async (...args: Value[]) => {
        calls += 1;
        const stored = Boolean(args[3]?.storedOnly);
        return {
          source: "ls-last-known", market: "kr", quote_axis: "unified",
          quotes: [pending ? pendingRow() : validRow(71_000)],
          ...(stored ? { stored_only: true } : { requested_codes: ["005930"] }),
        };
      },
    },
    "@/lib/api/client": {
      screenText: (text: string, fallback: string) => text || fallback,
      screenErrorMessage: (error: unknown, fallback: string) => {
        const text = error instanceof Error ? error.message : "";
        return text || fallback;
      },
    },
  }).useQuoteOnlyStream;
  const openStream = () => () => {};
  const props = { market: "kr", session: "UN", codes: ["005930"], enabled: true, timeframe: "D", openStream };
  r.mount(() => hook(props));
  await r.settle();
  assert.equal(r.render().pendingCloseCodes?.[0], "005930");
  assert.equal(r.timeoutCount(QUOTE_PENDING_CLOSE_RETRY_MS), 1);
  assert.equal(QUOTE_PENDING_CLOSE_MAX_RETRIES, 3);
  const afterInitial = calls;
  for (let retry = 1; retry <= QUOTE_PENDING_CLOSE_MAX_RETRIES; retry++) {
    assert.equal(r.fireTimeoutsAt(QUOTE_PENDING_CLOSE_RETRY_MS), 1);
    await r.settle();
    assert.equal(calls, afterInitial + retry * 2, `retry ${retry} runs stored + canonical`);
  }
  assert.equal(r.timeoutCount(QUOTE_PENDING_CLOSE_RETRY_MS), 0, "no more short timers after three retries");
  assert.ok(r.timers.size > 0, "30s interval remains active");
  pending = false;
  r.fireIntervalsAt(30_000);
  await r.settle();
  assert.deepEqual(r.render().pendingCloseCodes, []);
  assert.equal(r.render().byCode["005930"].price, 71_000);
});

// ── P1-3 display-only fallback and summary ──────────────────────────────────

test("P1-3 US ls-detail price is a display-only fallback, never a live/order quote", async (t) => {
  const oldFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = oldFetch; });
  globalThis.fetch = (async (input) => {
    const url = String(input);
    if (url.includes("/api/symbols/overseas/search")) return Response.json({ items: [{ symbol: "WMT", exchange: "NAS" }] });
    if (url.includes("/api/overseas-stock/quote/ls-detail")) {
      return Response.json({ fields: { price: 121.78, per: 45.93, eps: 2.62, w52_high: 135.16, w52_low: 80.1 } });
    }
    throw new Error(`unexpected request ${url}`);
  }) as typeof fetch;
  const patch = await usDeskLiveAdapter.fetchHero!({ code: "WMT", session: "regular", timeframe: "D", exchange: "NAS" });
  assert.deepEqual(patch.overlay.displayFallbackPrice, { code: "WMT", price: 121.78, source: "ls-detail" });
  assert.equal("byCode" in patch.overlay, false);
  const fallback: DeskLiveQuoteSnapshot = {
    kind: "snapshot", code: "WMT", price: 121.78, change: null, changeRate: null, open: null,
    high: null, low: null, volume: null, strength: null, tradeTime: "", ts: 0, axis: "regular",
    tradingDate: null, source: "detail_fallback", priceDate: "", quotedAt: null, observedAt: null,
    staleReason: "detail_fallback", durableAt: null,
  };
  const summary = deskSummary({}, "D", (n: number) => `$${n.toFixed(2)}`, String, fallback, true);
  const summaryText = (summary.tiles ?? []).map(tile => tile.value).join(" ");
  assert.match(summaryText, /121\.78/);
  assert.doesNotMatch(summaryText, /종가 미수신/);
});

test("P1-1/P1-3 source wiring keeps fallback out of order authority and axis isolation", () => {
  const controller = readFileSync(new URL("../useDeskController.ts", import.meta.url), "utf8");
  assert.match(controller, /displayFallback\?\.price/);
  assert.doesNotMatch(controller, /byCode[^\n]*displayFallback/);
  assert.match(controller, /lastPrice: symbolUnconfirmed \? null : eventPrice/);
  const krQuotes = readFileSync(new URL("./kr-quotes.ts", import.meta.url), "utf8");
  assert.match(krQuotes, /if \(!quote \|\| !quote\.present \|\| !\(quote\.price > 0\)\) return null;/);
});

// ── R4-P2-2: 비구독 KR 종목 NX 전환 시 quote bootstrap pending 종료 ──────────

const nxRow = (price = 201_500, axis = "nxt") => ({
  kind: "snapshot", market: "kr", symbol: "000250", quote_axis: axis,
  price, source: "daily_close", price_date: "2026-12-18", quoted_at: null,
  observed_at: null, stale_reason: "", durable_at: null, query_failed: false,
  requested_axis: axis, requested_axis_open: false, requested_axis_date: "2026-12-21",
});

function mountNxQuoteHook() {
  const r = runtime();
  const requests: Array<{ axis: string; stored: boolean; deferred: ReturnType<typeof deferred> }> = [];
  const hook = loadQuoteHook(r, {
    "@/lib/api/market": {
      getLastKnownPrices: (...args: Value[]) => {
        const request = deferred();
        requests.push({ axis: args[2], stored: Boolean(args[3]?.storedOnly), deferred: request });
        return request.promise;
      },
    },
    "@/lib/api/client": {
      screenText: (text: string, fallback: string) => text || fallback,
      screenErrorMessage: (error: unknown, fallback: string) => {
        const text = error instanceof Error ? error.message : "";
        return text || fallback;
      },
    },
  }).useQuoteOnlyStream;
  const props: Value = {
    market: "kr", session: "UN", codes: ["000250", "000660", "005930"], selectedCode: "000250",
    timeframe: "D", enabled: true, openStream: () => () => {},
  };
  r.mount(() => hook(props));
  return { r, props, requests };
}

async function resolveBootstrap(
  r: ReturnType<typeof runtime>,
  requests: Array<{ axis: string; stored: boolean; deferred: ReturnType<typeof deferred> }>,
  count: number,
  respond: (axis: string) => unknown = axis => ({
    source: "ls-last-known", market: "kr", quote_axis: axis, query_failed: false,
    quotes: [nxRow(201_500, axis)],
  }),
) {
  const target = requests[count - 1];
  target.deferred.resolve(respond(target.axis));
  await r.settle();
}

test("R4-P2-2 비구독 KR 종목 NX 전환 후 bootstrap이 완료되면 pending을 벗어나 NXT 일봉 종가를 표시한다", async () => {
  const { r, props, requests } = mountNxQuoteHook();
  await r.settle();
  await resolveBootstrap(r, requests, 1);
  await resolveBootstrap(r, requests, 2);
  assert.equal(r.render().bootstrapping, false);
  assert.equal(r.render().byCode["000250"]?.price, 201_500);

  props.session = "NX";
  r.render();
  await r.settle();
  assert.ok(requests.length >= 3);
  await resolveBootstrap(r, requests, 3);
  await resolveBootstrap(r, requests, requests.length);
  // canonical 조회가 끝나면 pending 고착 없이 NXT 일봉 종가·등락률이 채워진다.
  const settled = r.render();
  assert.equal(settled.bootstrapping, false);
  assert.equal(settled.byCode["000250"]?.price, 201_500);
  assert.equal(settled.byCode["000250"]?.axis, "NX");
});

test("R4-P2-2 비구독 KR 종목 NX 전환 bootstrap 조회가 실패해도 pending에서 정상 종료한다", async () => {
  const { r, props, requests } = mountNxQuoteHook();
  await r.settle();
  await resolveBootstrap(r, requests, 1);
  await resolveBootstrap(r, requests, 2);
  props.session = "NX";
  r.render();
  await r.settle();
  // 저장값은 실패(다음 조회 진행), 정식 조회도 실패한다.
  requests[2].deferred.reject(new Error("network down"));
  await r.settle();
  const canonical = requests[requests.length - 1];
  canonical.deferred.reject(new Error("network down"));
  await r.settle();
  const settled = r.render();
  assert.equal(settled.bootstrapping, false);
  assert.ok(settled.errorCodes.includes("000250"));
});
