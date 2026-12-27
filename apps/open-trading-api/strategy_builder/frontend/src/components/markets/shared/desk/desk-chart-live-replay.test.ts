import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import test from "node:test";
import { Children, isValidElement, type ComponentProps, type ReactNode } from "react";
import ts from "typescript";
import type { OverseasDeskChart } from "@/lib/api/overseas-market";
import type { DeskChartPanel } from "./DeskChartPanel";
import { directionColors } from "@/generated/frontend-shared/design/tokens";
import { KR_PRESENTATION, US_PRESENTATION } from "./presentation";
import type { DeskCandle } from "./types";
import type { DeskLiveTick, DeskSessionFormingBar } from "./live/types";

type Props = ComponentProps<typeof DeskChartPanel>;
type Cleanup = (() => void) | void;
type Effect = () => Cleanup;
type Slot = { value?: unknown; deps?: readonly unknown[]; effect?: Effect; cleanup?: Cleanup; layout?: boolean };
type Datum = { time: number; open?: number; high?: number; low?: number; close?: number; value?: number };

const DAY = Date.parse("2026-09-09T00:00:00Z") / 1000;
const BOUNDARY = DAY + 9 * 3600;
const HIST: DeskCandle = { time: DAY - 86_400, open: 90, high: 96, low: 88, close: 93, volume: 20 };
const PREFIX: DeskCandle = { time: DAY, open: 100, high: 105, low: 99, close: 104, volume: 20 };

function forming(session: "premarket" | "daytime" = "premarket"): DeskSessionFormingBar {
  return {
    schemaVersion: 1, displayOnly: true, symbol: "AAPL", tradingDate: "2026-09-09", session,
    sessionStartTs: BOUNDARY - 3600, windowStart: BOUNDARY - 3600, windowEnd: BOUNDARY,
    authorityGeneration: "authority", identityKey: session, asOf: BOUNDARY,
    nextBoundaryTs: BOUNDARY + 3600, state: "available", reason: "verified_prefix",
    kind: "own_feed_aggregate", priceBasis: "raw", bar: PREFIX,
    lastObservedPrefix: null, observedOneMinuteCount: 60, verifiedNoTradeCount: 0, requiredPrefixCount: 60,
    evidenceGeneration: "e", dataAsOf: BOUNDARY, dataAsOfReason: null, observedAt: BOUNDARY,
    validUntil: BOUNDARY + 30, retryAt: BOUNDARY + 30, deadlineMonoMs: 1_000_000,
    hasServerLifetime: true, capability: "confirmed", connection: "ok", diagnostics: null,
    supply: { source: "TR-1m", state: "unknown", reason: null, windowId: null, windowStart: null, windowEnd: null, policyRevision: null },
    apiAuthorityBefore: BOUNDARY,
  };
}

function tick(extra: Partial<DeskLiveTick> = {}): DeskLiveTick {
  return {
    code: "AAPL", axis: "premarket", price: 110, batchHigh: 110, batchLow: 110,
    tradeVolume: 2, accVolume: null, open: null, ts: (BOUNDARY + 10) * 1000,
    tradeTs: BOUNDARY + 10, priceBasis: "raw", requestGeneration: null, ...extra,
  };
}

const noop = () => {};
function series() {
  const rows = new Map<number, Datum>();
  return {
    applyOptions: noop,
    setData(data: Datum[]) {
      rows.clear();
      for (const row of data) rows.set(row.time, row);
    },
    update(row: Datum) { rows.set(row.time, row); },
    data: () => [...rows.values()],
  };
}

const sourceUrl = new URL("./DeskChartPanel.tsx", import.meta.url);
const panelJs = ts.transpileModule(readFileSync(process.env.DESK_CHART_TEST_SOURCE ?? sourceUrl, "utf8"), {
  compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.ReactJSX },
}).outputText;

// Deterministic commit/effect runner (as in desk-stale.test.ts). Use the real
// React JSX, component and pure live helpers; supply only the host APIs it uses.
function mount(
  overrides: Partial<Props>,
  initialTick: DeskLiveTick | null = null,
  options: { withHeaderStyle?: boolean } = {},
) {
  const slots: Slot[] = [];
  const pending = new Set<number>();
  let cursor = 0;
  let dirty = true;
  const next = () => slots[cursor++] ??= {};
  const changed = (old: readonly unknown[] | undefined, deps: readonly unknown[] | undefined) =>
    !old || !deps || old.length !== deps.length || deps.some((dep, i) => !Object.is(dep, old[i]));
  const useMemo = (fn: () => unknown, deps: readonly unknown[]) => {
    const slot = next();
    if (changed(slot.deps, deps)) Object.assign(slot, { value: fn(), deps });
    return slot.value;
  };
  const effect = (layout: boolean) => (fn: Effect, deps?: readonly unknown[]) => {
    const index = cursor;
    const slot = next();
    if (changed(slot.deps, deps)) pending.add(index);
    Object.assign(slot, { deps, effect: fn, layout });
  };
  const react = {
    memo: (fn: unknown) => fn,
    useMemo,
    useCallback: (fn: unknown, deps: readonly unknown[]) => useMemo(() => fn, deps),
    useRef: (current: unknown) => useMemo(() => ({ current }), []),
    useState: (init: unknown) => {
      const slot = next();
      if (!("value" in slot)) slot.value = typeof init === "function" ? init() : init;
      return [slot.value, (value: unknown) => {
        const nextValue = typeof value === "function" ? value(slot.value) : value;
        if (!Object.is(slot.value, nextValue)) { slot.value = nextValue; dirty = true; }
      }];
    },
    useEffect: effect(false),
    useLayoutEffect: effect(true),
    useSyncExternalStore: (_subscribe: unknown, snapshot: () => unknown) => snapshot(),
  };

  let candle = series();
  let volume = series();
  let last = initialTick;
  const listeners = new Set<(value: DeskLiveTick) => void>();
  const props: Props = {
    presentation: US_PRESENTATION,
    instrument: { code: "AAPL", name: "Apple", exchange: "NAS" },
    theme: "dark", candles: [HIST], status: { phase: "live" },
    ticks: {
      subscribe(listener) { listeners.add(listener); return () => { listeners.delete(listener); }; },
      getLast: () => last,
    },
    ...overrides,
  };
  const require = createRequire(sourceUrl);
  const exported = {} as { DeskChartPanel: (props: Props) => ReactNode };
  new Function("require", "exports", "document", panelJs)((name: string) => {
    if (name === "react") return react;
    if (name === "lightweight-charts") return {
      CandlestickSeries: "candle", HistogramSeries: "volume", LineSeries: "line",
      TickMarkType: {},
      createChart() {
        candle = series(); volume = series();
        return {
          addSeries: (kind: string) => kind === "candle" ? candle : kind === "volume" ? volume : series(),
          panes: () => [], applyOptions: noop, remove: noop, clearCrosshairPosition: noop,
          timeScale: () => ({
            subscribeVisibleLogicalRangeChange: noop, unsubscribeVisibleLogicalRangeChange: noop,
            fitContent: noop, setVisibleLogicalRange: noop, getVisibleLogicalRange: () => null,
          }),
          subscribeCrosshairMove: noop, unsubscribeCrosshairMove: noop,
        };
      },
    };
    return require(name);
  }, exported, { activeElement: null });

  let header: { dataset: Record<string, string>; textContent: string; style?: { color: string } } = options.withHeaderStyle
    ? { dataset: {}, textContent: "", style: { color: "" } }
    : { dataset: {}, textContent: "" };
  let committedHeader: string | undefined;
  let headerKey: string | null = null;
  const buttonHandlers = new Map<string, () => void>();
  const canvas = { dataset: {}, clientWidth: 800 };
  const readout = { style: {}, textContent: "" };
  function commit(children: ReactNode) {
    Children.forEach(children, (node) => {
      if (!isValidElement<{ ref?: { current: unknown }; children?: ReactNode; "data-desk-chart-close"?: string; onClick?: () => void }>(node)) return;
      const { ref, children, "data-desk-chart-close": isHeader, onClick } = node.props;
      if (node.type === "button" && typeof children === "string" && onClick) {
        buttonHandlers.set(children, onClick);
      }
      if (ref && isHeader !== undefined) {
        if (headerKey !== node.key) {
          header = options.withHeaderStyle
            ? { dataset: {}, textContent: "", style: { color: "" } }
            : { dataset: {}, textContent: "" };
          headerKey = node.key;
          committedHeader = undefined;
        }
        assert.equal(typeof children, "string");
        const text = children as string;
        if (committedHeader !== text) header.textContent = text;
        committedHeader = text;
        ref.current = header;
      } else if (ref) {
        ref.current = Object.hasOwn(node.props, "data-desk-chart-canvas") ? canvas : node.type === "input" ? {} : readout;
      }
      commit(children);
    });
  }
  const flush = (indices: number[]) => {
    const ordered = [...indices.filter(i => slots[i].layout), ...indices.filter(i => !slots[i].layout)];
    for (const i of ordered) slots[i].cleanup?.();
    for (const i of ordered) slots[i].cleanup = slots[i].effect?.();
  };
  function render(mutate: Partial<Props> = {}) {
    Object.assign(props, mutate);
    for (let i = 0; i < 20; i++) {
      cursor = 0; dirty = false;
      const jsx = exported.DeskChartPanel(props);
      if (dirty) continue;
      commit(jsx);
      const indices = [...pending];
      pending.clear();
      flush(indices);
      if (!dirty) return;
    }
    assert.fail("chart render did not settle");
  }
  render();
  return {
    render,
    publish(value: DeskLiveTick) {
      last = value;
      for (const listener of listeners) listener(value);
      render();
    },
    replayMountEffects() {
      flush(slots.flatMap((slot, index) => slot.effect ? [index] : []));
      render();
      assert.equal(listeners.size, 1);
    },
    values() {
      const point = candle.data().at(-1);
      return [point?.open, point?.high, point?.low, point?.close, volume.data().at(-1)?.value];
    },
    header: () => header,
    clickButton(label: string) {
      const handler = buttonHandlers.get(label);
      assert.ok(handler, `button "${label}" not found`);
      handler();
      render();
    },
  };
}

function expectHeader(m: ReturnType<typeof mount>, ohlc: number[], live: boolean, presentation = US_PRESENTATION) {
  assert.equal(m.header().textContent, ["시", "고", "저", "종"].map((label, i) => `${label} ${presentation.price(ohlc[i])}`).join(" · "));
  assert.equal(m.header().dataset.deskChartLive, live ? "true" : undefined);
}

test("6A-2a: D restores the socket OHLC across rerender, renewal and rebase", () => {
  for (const session of ["premarket", "daytime"] as const) {
    const f = forming(session);
    const m = mount({ selectedSession: session, sessionFormingBar: f, liveBarPolicy: "official_regular_daily" });
    m.publish(tick({ axis: session }));
    m.publish(tick({ axis: session, tradeTs: BOUNDARY + 65, price: 108, tradeVolume: 3 }));
    for (const props of [{ livePrice: 108 }, { sessionFormingBar: { ...f, validUntil: BOUNDARY + 90 } }] as Partial<Props>[]) {
      m.render(props);
      assert.deepEqual(m.values(), [100, 110, 99, 108, 25]);
      expectHeader(m, [100, 110, 99, 108], true);
    }
    m.render({ sessionFormingBar: { ...f, apiAuthorityBefore: BOUNDARY + 60, bar: { ...PREFIX, high: 106, close: 106, volume: 23 } } });
    assert.deepEqual(m.values(), [100, 108, 99, 108, 26]);
    expectHeader(m, [100, 108, 99, 108], true);
  }
});

test("6A-2a: withdrawn, absorbed or out-of-context tail never owns the header", () => {
  const f = forming();
  const first = tick();
  const m = mount({ selectedSession: f.session!, sessionFormingBar: f, liveBarPolicy: "official_regular_daily" });
  for (const state of ["stale", "supply_paused", "unavailable"] as const) {
    m.render({ sessionFormingBar: f });
    m.publish(first);
    expectHeader(m, [100, 110, 99, 110], true);
    m.render({ sessionFormingBar: { ...f, state, bar: null, lastObservedPrefix: state === "supply_paused" ? PREFIX : null } });
    expectHeader(m, state === "supply_paused" ? [100, 105, 99, 104] : [90, 96, 88, 93], false);
  }
  // Same API OHLC string: React's diff alone does not overwrite live text.
  m.render({ sessionFormingBar: { ...f, apiAuthorityBefore: BOUNDARY + 60 } });
  assert.deepEqual(m.values(), [100, 105, 99, 104, 20]);
  expectHeader(m, [100, 105, 99, 104], false);
  m.render({ sessionFormingBar: f });
  m.publish(tick());
  for (const timeframe of ["W", "M", "Y"] as const) {
    m.render({ timeframe, liveBarPolicy: "off" });
    m.publish(tick({ axis: "regular" }));
    assert.deepEqual(m.values(), [90, 96, 88, 93, 20]);
    expectHeader(m, [90, 96, 88, 93], false);
  }
  m.render({ timeframe: "D", selectedSession: "after", sessionFormingBar: null, liveBarPolicy: "official_regular_daily" });
  m.publish(tick({ axis: "after" }));
  expectHeader(m, [90, 96, 88, 93], false);
});

test("6A-2a: buffered D tick replays on mount, remount and arrival of its API boundary", () => {
  const f = forming();
  const props: Partial<Props> = { selectedSession: "premarket", liveBarPolicy: "official_regular_daily" };
  const first = tick({ code: " aapl " });
  for (const m of [mount({ ...props, sessionFormingBar: f }, first), mount({ ...props, sessionFormingBar: f }, first)]) {
    assert.deepEqual(m.values(), [100, 110, 99, 110, 22]);
    expectHeader(m, [100, 110, 99, 110], true);
    m.replayMountEffects();
    m.publish(first);
    assert.deepEqual(m.values(), [100, 110, 99, 110, 22]);
  }
  const delayed = mount(props, first);
  assert.equal(delayed.values()[3], 93);
  delayed.render({ sessionFormingBar: f });
  assert.deepEqual(delayed.values(), [100, 110, 99, 110, 22]);
  const tooOld = mount(props, first);
  tooOld.render({ sessionFormingBar: { ...f, apiAuthorityBefore: BOUNDARY + 60 } });
  assert.deepEqual(tooOld.values(), [100, 105, 99, 104, 20]);
  expectHeader(tooOld, [100, 105, 99, 104], false);
});

test("6A-2a: buffered minute tick waits for matching generation and retains one volume contribution", () => {
  const deskChart = {
    symbol: "AAPL", period: "1m", requestGeneration: "request-2", authority: { state: "open" },
    apiObservation: { request_generation: 2, api_authority_before: BOUNDARY },
    windows: [{ session: "premarket", tradingDate: "2026-09-09", sessionStartTs: BOUNDARY - 60, endTs: BOUNDARY + 60 }],
  } as unknown as OverseasDeskChart;
  const first = tick({ requestGeneration: "request-2" });
  const props: Partial<Props> = { timeframe: "1m", selectedSession: "all", liveBarPolicy: "desk_all_sessions", officialCandles: [HIST] };
  const delayed = mount({ ...props, candles: undefined, officialCandles: undefined, liveBarPolicy: undefined }, first);
  assert.equal(delayed.values()[3], undefined);
  delayed.render({ ...props, candles: [HIST], deskChart });
  for (const m of [delayed, mount({ ...props, deskChart }, first)]) {
    assert.deepEqual(m.values(), [110, 110, 110, 110, 2]);
    m.replayMountEffects();
    const next = tick({ requestGeneration: "request-2", tradeTs: BOUNDARY + 20, price: 111, tradeVolume: 3 });
    m.publish(next);
    m.publish(first);
    m.publish(next);
    m.render({ livePrice: 115 });
    assert.deepEqual(m.values(), [110, 111, 110, 111, 5]);
    expectHeader(m, [110, 111, 110, 111], true);
  }
  const wrong = mount(props, tick({ requestGeneration: "request-1" }));
  wrong.render({ deskChart });
  assert.deepEqual(wrong.values(), [90, 96, 88, 93, 20]);
});

test("6A-2a: symbol and official daily axis gates apply to replay and delivery; HTTP polls keep authority", () => {
  const official = { ...PREFIX, unsettled: true };
  const props: Partial<Props> = {
    selectedSession: "after", candles: [official], liveBarPolicy: "official_regular_daily",
  };
  for (const rejected of [tick({ code: "MSFT", axis: "regular" }), tick({ axis: "after" })]) {
    const m = mount(props, rejected);
    m.publish(rejected);
    assert.deepEqual(m.values(), [100, 105, 99, 104, 20]);
    expectHeader(m, [100, 105, 99, 104], false);
  }
  const regular = mount({ ...props, selectedSession: "regular" }, tick({ axis: "regular" }));
  assert.equal(regular.values()[3], 110);
  regular.render({ candles: [{ ...official, close: 103 }] });
  assert.deepEqual(regular.values(), [100, 105, 99, 103, 20]);
  expectHeader(regular, [100, 105, 99, 103], false);

  // A newly opened server-authority minute accumulates volume on each new
  // delivery, so a replay after an intervening tick exercises the bus dedup.
  const krFirst = tick({ code: "A005930", axis: "J" });
  const kr = mount({ presentation: KR_PRESENTATION, instrument: { code: "005930", name: "fixture" },
    timeframe: "1m", selectedSession: "J", candleAxis: "J", candles: [{ ...HIST, time: BOUNDARY - 60 }] }, krFirst);
  kr.replayMountEffects();
  assert.equal(kr.values()[4], 2);
  kr.publish(tick({ code: "005930", axis: "J", tradeTs: BOUNDARY + 20, price: 110, tradeVolume: 3 }));
  kr.publish(krFirst);
  assert.equal(kr.values()[4], 5);
});

test("D580-5: KR J D 장후 시간외 보기에서는 실시간 틱이 차단되고, 정규장 보기에서는 동일 축 틱과 헤더 색상이 동기화된다", () => {
  const prevBar: DeskCandle = { time: DAY - 86_400, open: 1000, high: 1050, low: 980, close: 1000, volume: 100 };
  const todayBar: DeskCandle = { time: DAY, open: 1000, high: 1020, low: 990, close: 1010, volume: 500, unsettled: true };
  const dir = directionColors("dark", "kr");
  const m = mount(
    {
      presentation: KR_PRESENTATION,
      instrument: { code: "005930", name: "삼성전자" },
      theme: "dark",
      timeframe: "D",
      selectedSession: "J",
      candleAxis: "J",
      liveBarPolicy: "exact_axis_period",
      candles: [prevBar, todayBar],
    },
    null,
    { withHeaderStyle: true },
  );

  // 정규장 보기: 동일 축(J) 하락 틱 반영 + 헤더 텍스트/색상 동기화
  m.publish(tick({ code: "005930", axis: "J", price: 950, batchHigh: 950, batchLow: 950, accVolume: 700 }));
  assert.deepEqual(m.values(), [1000, 1020, 950, 950, 700]);
  expectHeader(m, [1000, 1020, 950, 950], true, KR_PRESENTATION);
  assert.equal(m.header().style?.color, dir.down);

  // 정규장 보기: 동일 축(J) 상승 틱 반영 + 헤더 상승 색 동기화
  m.publish(tick({ code: "005930", axis: "J", price: 1080, batchHigh: 1080, batchLow: 1080, accVolume: 900 }));
  assert.deepEqual(m.values(), [1000, 1080, 950, 1080, 900]);
  expectHeader(m, [1000, 1080, 950, 1080], true, KR_PRESENTATION);
  assert.equal(m.header().style?.color, dir.up);

  // 장후 시간외 보기 토글 활성화 -> 라이브 held 초기화, 헤더 복원, 이후 J 틱 차단
  m.clickButton("장후 시간외 보기");
  assert.deepEqual(m.values(), [1000, 1020, 990, 1010, 500]);
  expectHeader(m, [1000, 1020, 990, 1010], false, KR_PRESENTATION);
  assert.equal(m.header().style?.color, dir.up);

  m.publish(tick({ code: "005930", axis: "J", price: 1200, batchHigh: 1200, batchLow: 1200, accVolume: 1500 }));
  assert.deepEqual(m.values(), [1000, 1020, 990, 1010, 500]);
  expectHeader(m, [1000, 1020, 990, 1010], false, KR_PRESENTATION);
});

test("D580-6: D/W/M/Y 전환 직후 초기 candles:undefined -> 새 캔들 도착 시 버퍼된 ticks.getLast() 1회 반영 및 이후 HTTP 폴 재적용 금지", () => {
  for (const timeframe of ["D", "W", "M", "Y"] as const) {
    const buffered = tick({
      code: "005930",
      axis: "UN",
      price: 1120,
      batchHigh: 1120,
      batchLow: 1120,
      accVolume: 888,
    });
    const prevBar: DeskCandle = { time: DAY - 86_400, open: 1000, high: 1050, low: 980, close: 1000, volume: 100 };
    const currentBar: DeskCandle = { time: DAY, open: 1000, high: 1050, low: 990, close: 1030, volume: 5000, unsettled: true };
    const m = mount(
      {
        presentation: KR_PRESENTATION,
        instrument: { code: "005930", name: "삼성전자" },
        theme: "dark",
        timeframe,
        selectedSession: "UN",
        candleAxis: "UN",
        liveBarPolicy: "off",
        candles: undefined,
      },
      buffered,
    );
    assert.equal(m.values()[3], undefined);

    // 첫 캔들 도착: 버퍼된 틱이 즉시 1회 반영된다.
    m.render({ candles: [prevBar, currentBar], liveBarPolicy: "exact_axis_period" });
    assert.deepEqual(m.values(), [1000, 1120, 990, 1120, timeframe === "D" ? 888 : 5000], `${timeframe} initial replay`);
    expectHeader(m, [1000, 1120, 990, 1120], true, KR_PRESENTATION);

    // 후속 HTTP 폴 도착: 과거 버퍼 틱은 절대 재적용되지 않는다.
    m.render({ candles: [prevBar, { ...currentBar, close: 1040, high: 1060 }], liveBarPolicy: "exact_axis_period" });
    assert.deepEqual(m.values(), [1000, 1060, 990, 1040, 5000], `${timeframe} subsequent HTTP poll keeps authority`);
    expectHeader(m, [1000, 1060, 990, 1040], false, KR_PRESENTATION);
  }
});
