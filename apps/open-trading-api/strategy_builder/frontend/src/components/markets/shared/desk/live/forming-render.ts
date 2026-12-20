import { selectIndicatorBars } from "./chart-projection";
import { socketTail } from "./api-socket-tail";
/**
 * N15-R3-5 (F-6) — per-candle render data of the D "today" cell.
 *
 * Pure functions only (no React, no chart library, no clock). The browser
 * never assembles an OHLCV here: every value comes from the server envelope
 * (`DeskSessionFormingBar`) or the official D rows, and this module only
 * decides WHERE and in WHICH design-token colours the one display cell is
 * drawn.
 *
 *  - provider_unsettled / quote_seed (regular/after): the value is the base's
 *    own current row (regular-basis provider D, or the regular quote seed).
 *    That row keeps its indicators and its regular-authority tick input; only
 *    its colour and border change.
 *  - own_feed_aggregate (premarket/daytime) and a supply-paused last verified
 *    prefix: a display overlay slot appended AFTER the official rows. It is
 *    never an indicator input (the indicator arrays stay aligned with the
 *    official rows), never a tick target, and it never duplicates an official
 *    row of the same label (that row wins).
 *  - W/M/Y and minute frames never get a slot or a forming style.
 *
 * Colours come only from the generated design tokens (`tokens.ts`); the
 * approved theme is not extended.
 */
import {
  DESIGN_TOKENS,
  TRADING_VIEW_THEMES,
  directionColors,
  withAlpha,
  type MarketId,
  type ThemeName,
} from "@/generated/frontend-shared/design/tokens";
import type { DeskCandle, DeskIndicators } from "../types";
import type { OverseasDeskChart } from "@/lib/api/overseas-market";
import {
  isoDay,
  liveSampleGateForPolicy,
  mergeLiveSample,
  newLiveBar,
  planDeskAllSessionTick,
  planLiveBar,
  type LiveBarPlan,
} from "./chart-bar";
import type { DeskLiveAxis, DeskLiveBarPolicy, DeskSessionFormingBar } from "./types";

/** Which display cell the today slot is. */
export type DeskFormingSlotKind =
  | "provider_unsettled"
  | "quote_seed"
  | "own_feed_aggregate"
  | "paused_prefix";

/**
 * - `styled_existing`: the provider value IS the official current row (styled).
 * - `appended`: an own-feed/paused overlay slot after the official rows.
 * - `duplicate_suppressed`: an official row already has that label; it wins.
 * - `out_of_order`: the label is before the last official row (never drawn).
 * - `provider_row_absent`: a provider F without its base row (never invented).
 * - `none`: no display value (or not D).
 */
export type DeskFormingSlotStatus =
  | "none"
  | "styled_existing"
  | "appended"
  | "duplicate_suppressed"
  | "out_of_order"
  | "provider_row_absent";

export type DeskFormingCandleStyle = {
  color: string;
  borderColor: string;
  wickColor: string;
  volumeColor: string;
};

/** One candlestick render datum (lightweight-charts per-bar colour fields). */
type DeskPriceRenderCandle = DeskCandle & {
  color?: string;
  borderColor?: string;
  wickColor?: string;
  /** Set only on the today display cell (crosshair/test attribution). */
  formingSlot?: DeskFormingSlotKind;
};

export type DeskRenderCandle = DeskPriceRenderCandle | ({time:number} & {
  [K in Exclude<keyof DeskPriceRenderCandle, "time">]?: never;
});
export type DeskRenderVolume = { time: number; value?: number; color?: string };

export type DeskFormingRender = {
  candles: DeskRenderCandle[];
  volumes: DeskRenderVolume[];
  /** Bars on the time scale (official rows + an appended slot). */
  total: number;
  /** The rows line indicators are drawn against: the official rows only. */
  indicatorRows: DeskCandle[];
  slot: {
    status: DeskFormingSlotStatus;
    kind: DeskFormingSlotKind | null;
    time: number | null;
    style: DeskFormingCandleStyle | null;
  };
  /**
   * The official indicators' actual last basis: the last official row with a
   * computed indicator value. The display cell is never part of it.
   */
  indicatorBasis: {
    time: number | null;
    tradingDate: string | null;
    /** The basis row is the provider's unsettled current D (regular inputs). */
    includesUnsettled: boolean;
  };
};

/**
 * Design-token style of one display cell. Every kind is distinct in body,
 * border and wick, not only in its text label:
 *  - provider_unsettled: solid direction body, primary border.
 *  - quote_seed: half-tone direction body, muted border and wick.
 *  - own_feed_aggregate: hollow direction body, primary border and wick.
 *  - paused_prefix: hollow muted body, muted border and wick (not current).
 */
export function deskFormingCandleStyle(
  kind: DeskFormingSlotKind,
  theme: ThemeName,
  market: MarketId,
  rising: boolean,
): DeskFormingCandleStyle {
  const direction = directionColors(theme, market);
  const body = rising ? direction.up : direction.down;
  const primary = DESIGN_TOKENS[theme].primary;
  const muted = TRADING_VIEW_THEMES[theme].muted;
  switch (kind) {
    case "provider_unsettled":
      return { color: body, borderColor: primary, wickColor: body, volumeColor: withAlpha(primary, 0.45) };
    case "quote_seed":
      return { color: withAlpha(body, 0.55), borderColor: muted, wickColor: muted, volumeColor: withAlpha(muted, 0.45) };
    case "own_feed_aggregate":
      return { color: withAlpha(body, 0.18), borderColor: primary, wickColor: primary, volumeColor: withAlpha(primary, 0.25) };
    case "paused_prefix":
      return { color: withAlpha(muted, 0.18), borderColor: muted, wickColor: muted, volumeColor: withAlpha(muted, 0.25) };
  }
}

/** Official-row styling that predates N15-F (attribution/evidence). */
function officialRowRender(row: DeskCandle, muted: string): DeskRenderCandle {
  if (row.estimate === "no_trade_display") {
    return { ...row, color: "transparent", borderColor: muted, wickColor: muted };
  }
  if (row.estimate === "contains_estimated_minutes") {
    return { ...row, borderColor: muted, wickColor: muted };
  }
  if (row.attribution === "unconfirmed") {
    return { ...row, color: muted, borderColor: muted, wickColor: muted };
  }
  if (row.evidenceState && row.evidenceState !== "final" && row.evidenceState !== "forming") {
    return { ...row, borderColor: muted, wickColor: muted };
  }
  return row;
}

function officialVolume(row: DeskCandle, muted: string): DeskRenderVolume {
  return {
    time: row.time,
    value: row.volume,
    // `provisional`(정산 전) 거래량도 확정 봉과 같은 색으로 그리지 않는다 —
    // 미국 D/W/M/Y 부분치가 확정 거래량처럼 보이면 안 된다(국장·미장 공용).
    ...(row.attribution === "unconfirmed" || row.estimate || row.provisional === true
      ? { color: withAlpha(muted, 0.45) }
      : {}),
  };
}

/** Last official index with any computed indicator value (null = none). */
function indicatorBasisIndex(rows: DeskCandle[], indicators?: DeskIndicators | null): number | null {
  const eligible = new Set(selectIndicatorBars(rows));
  if (!indicators) {
    const last = rows.findLastIndex(row => eligible.has(row));
    return last >= 0 ? last : null;
  }
  const series = [
    indicators.ma5, indicators.ma20, indicators.ma60, indicators.ma120,
    indicators.wma30, indicators.bbUpper, indicators.bbLower, indicators.rsi14,
  ];
  for (let index = rows.length - 1; index >= 0; index -= 1) {
    if (rows[index].estimate === "no_trade_display") continue;
    if (series.some((values) => values[index] != null)) return index;
  }
  return null;
}

/** The display value and kind the server sent for the today cell, if any. */
function formingValue(
  forming: DeskSessionFormingBar,
): { kind: DeskFormingSlotKind; bar: Readonly<DeskCandle> } | null {
  if (forming.state === "available" && forming.bar && forming.kind) {
    return { kind: forming.kind, bar: forming.bar };
  }
  if (forming.state === "supply_paused" && forming.lastObservedPrefix) {
    return { kind: "paused_prefix", bar: forming.lastObservedPrefix };
  }
  return null;
}

/**
 * Candle/volume render data for one chart frame. `rows` are the official
 * rows exactly as the indicators were computed from them.
 */
export function deskFormingRender(input: {
  rows: DeskCandle[];
  forming: DeskSessionFormingBar | null | undefined;
  timeframe: string;
  theme: ThemeName;
  market: MarketId;
  indicators?: DeskIndicators | null;
  timeSlots?: {time:number}[];
}): DeskFormingRender {
  const { rows, forming, timeframe, theme, market } = input;
  const muted = TRADING_VIEW_THEMES[theme].muted;
  const candles: DeskRenderCandle[] = rows.map((row) => officialRowRender(row, muted));
  const volumes: DeskRenderVolume[] = rows.map((row) => officialVolume(row, muted));
  if (timeframe.endsWith("m") && input.timeSlots?.length) {
    const realTimes = new Set(rows.map(row => row.time));
    for (const {time} of input.timeSlots) if (time > (rows[0]?.time ?? Infinity) && time < (rows.at(-1)?.time ?? -Infinity) && !realTimes.has(time)) {
      candles.push({time}); volumes.push({time});
    }
    candles.sort((a,b) => a.time-b.time); volumes.sort((a,b) => a.time-b.time);
  }
  const basisIndex = indicatorBasisIndex(rows, input.indicators);
  const basisRow = basisIndex == null ? null : rows[basisIndex];
  const result: DeskFormingRender = {
    candles,
    volumes,
    total: candles.length,
    indicatorRows: rows,
    slot: { status: "none", kind: null, time: null, style: null },
    indicatorBasis: {
      time: basisRow?.time ?? null,
      tradingDate: basisRow ? basisRow.tradingDate ?? isoDay(basisRow.time) : null,
      // 미확정(형성 중·확정 대기) 봉이 지표 계산에 들어갔으면 알린다 — 막는 것이 아니라 알리는 것이다.
      // 국장·미장 단일 공용 경로: `provisional`(정산 전)과 `unsettled`(진행 중)를 같이 본다.
      includesUnsettled: rows.slice(0, (basisIndex ?? -1) + 1).some(row => row.provisional === true || row.unsettled === true),
    },
  };
  if (timeframe !== "D" || !forming) return result;
  const value = formingValue(forming);
  if (!value) return result;
  const { kind, bar } = value;
  const style = deskFormingCandleStyle(kind, theme, market, bar.close >= bar.open);
  result.slot = { status: "none", kind, time: bar.time, style };
  const index = rows.findIndex((row) => row.time === bar.time);
  if (kind === "provider_unsettled" || kind === "quote_seed") {
    // The provider value is the official current row itself: style it, keep
    // its values, indicators and tick eligibility. Never invent a row.
    if (index < 0) {
      result.slot.status = "provider_row_absent";
      return result;
    }
    const row = candles[index];
    if (row.open == null) return result;
    candles[index] = { ...row, color: style.color, borderColor: style.borderColor, wickColor: style.wickColor, formingSlot: kind };
    volumes[index] = { ...volumes[index], color: style.volumeColor };
    result.slot.status = "styled_existing";
    return result;
  }
  if (index >= 0) {
    // Same label as an official row (e.g. the just-settled D): it wins.
    result.slot.status = "duplicate_suppressed";
    return result;
  }
  const last = rows[rows.length - 1];
  if (last && bar.time < last.time) {
    result.slot.status = "out_of_order";
    return result;
  }
  // The server's value as-is: no `unsettled`, so no live tick can paint it.
  candles.push({
    time: bar.time,
    open: bar.open,
    high: bar.high,
    low: bar.low,
    close: bar.close,
    volume: bar.volume,
    tradingDate: bar.tradingDate,
    origin: bar.origin,
    color: style.color,
    borderColor: style.borderColor,
    wickColor: style.wickColor,
    formingSlot: kind,
  });
  volumes.push({ time: bar.time, value: bar.volume, color: style.volumeColor });
  result.total = candles.length;
  result.slot.status = "appended";
  return result;
}

/**
 * "Show the last N bars" over the rendered time scale (an appended display
 * slot counts as one bar). null = show everything (fit content).
 */
export function deskVisibleLogicalRange(
  total: number,
  bars: number | null,
): { from: number; to: number } | null {
  if (bars == null || total === 0 || bars >= total) return null;
  // End on the last data slot, matching the chart's fixed right edge.
  return { from: total - bars, to: total - 1 };
}

/** Bars actually visible in a logical range, clamped to the rendered data. */
export function deskVisibleBarCount(
  range: { from: number; to: number } | null,
  total: number,
): number | null {
  if (!range || total === 0) return null;
  const from = Math.max(0, Math.round(range.from));
  const to = Math.min(total - 1, Math.round(range.to));
  const bars = to - from + 1;
  return bars < 1 ? null : bars;
}

/** "최근 N봉만 표시" re-apply state. `explicit` marks a user-selected N/zoom. */
export type DeskVisibleBarsState = { bars: number | null; explicit: boolean };

/** Context switches reset both the explicit flag and a count pinned for the old timeframe. */
export function resetDeskVisibleBarsOnContextChange(
  current: DeskVisibleBarsState,
  sameContext: boolean,
): DeskVisibleBarsState {
  return sameContext ? current : { bars: null, explicit: false };
}

/** Range events sync the re-apply count only while the user owns it (explicit N/zoom). */
export function deskVisibleBarsAfterRange(
  current: DeskVisibleBarsState,
  observedBars: number,
): DeskVisibleBarsState {
  if (!current.explicit || current.bars === observedBars) return current;
  return { ...current, bars: observedBars };
}

/** Input commit: empty = auto/fit, invalid = restore the current count, valid = explicit N. */
export function resolveDeskVisibleBarsCommit(
  current: DeskVisibleBarsState,
  rawInput: string,
  totalBars: number,
): { state: DeskVisibleBarsState; display: string | null; apply: boolean } {
  const raw = rawInput.trim();
  if (raw === "") return { state: { bars: null, explicit: false }, display: null, apply: true };
  const n = Math.floor(Number(raw));
  if (!Number.isFinite(n) || n < 5) {
    const shown = current.bars != null && totalBars > 0
      ? Math.min(current.bars, totalBars)
      : (current.bars ?? (totalBars > 0 ? totalBars : null));
    return { state: current, display: shown == null ? "" : String(shown), apply: false };
  }
  return { state: { bars: n, explicit: true }, display: String(n), apply: true };
}

/**
 * One apply pass: an automatic short series only keeps its input in sync and
 * never becomes the re-apply target; an explicit count applies its window.
 */
export function planDeskVisibleBarsApplication(
  current: DeskVisibleBarsState,
  total: number,
): { range: { from: number; to: number } | null; autoSyncInput: number | null } {
  const range = deskVisibleLogicalRange(total, current.bars);
  if (range != null) return { range, autoSyncInput: null };
  return { range: null, autoSyncInput: !current.explicit && total > 0 ? total : null };
}

/**
 * N15-R3-5 (R35-01) — the render datum of one live-tick update. The merged
 * bar is the OFFICIAL row's value (it stays the indicator/merge input, with
 * no display metadata); only the datum handed to the chart is styled again:
 * a provider-D / quote-seed today cell keeps its source style with the
 * direction of the updated price, other rows keep their pre-N15 styling.
 */
export function deskLiveBarRender(
  bar: DeskCandle,
  rendered: DeskRenderCandle | undefined,
  theme: ThemeName,
  market: MarketId,
): { candle: DeskRenderCandle; volume: DeskRenderVolume } {
  const kind = rendered?.time === bar.time ? rendered.formingSlot : undefined;
  if (kind === "provider_unsettled" || kind === "quote_seed") {
    const style = deskFormingCandleStyle(kind, theme, market, bar.close >= bar.open);
    return {
      candle: { ...bar, color: style.color, borderColor: style.borderColor, wickColor: style.wickColor, formingSlot: kind },
      volume: { time: bar.time, value: bar.volume, color: style.volumeColor },
    };
  }
  const muted = TRADING_VIEW_THEMES[theme].muted;
  return { candle: officialRowRender(bar, muted), volume: officialVolume(bar, muted) };
}

/** One live sample (tick bus or poll fallback) as the panel receives it. */
export type DeskLiveSample = {
  price: number;
  /** First received price of this bucket batch, never the daily open. */
  batchOpen?: number;
  high?: number;
  low?: number;
  tsSec: number;
  tradeVolume?: number;
  accVolume?: number | null;
  axis?: DeskLiveAxis | null;
  code?: string;
  tradeTs?: number | null;
  priceBasis?: string | null;
  requestGeneration?: string | null;
};

export type DeskLiveTickResult =
  | { kind: "none" }
  | {
      kind: "update";
      /** Unstyled official value (kept as the next merge base). */
      bar: DeskCandle;
      candle: DeskRenderCandle;
      volume: DeskRenderVolume;
    };

/**
 * The whole live-tick decision of the chart panel as a pure function: gate
 * (policy/axis), all-session binding, bar plan, merge and the styled render
 * datum. Ticks never paint while a D display slot (own-feed / paused prefix)
 * follows the official rows; outside the regular axis the official D is not
 * touched (policy `official_regular_daily`).
 */
export function deskLiveTickUpdate(input: {
  rows: DeskCandle[];
  /** The bar a previous tick already merged onto these same rows, if any. */
  held: DeskCandle | null;
  render: DeskFormingRender;
  policy: DeskLiveBarPolicy;
  candleAxis: DeskLiveAxis | null | undefined;
  deskChart: OverseasDeskChart | null | undefined;
  code: string;
  timeframe: string;
  sample: DeskLiveSample;
  theme: ThemeName;
  market: MarketId;
}): DeskLiveTickResult {
  const { rows, sample, timeframe } = input;
  if (input.policy === "desk_all_sessions" && (input.deskChart?.apiObservation || input.deskChart?.nativeBucketObservation)) {
    const bar = socketTail(input.deskChart, input.code, timeframe, input.held, sample, rows.at(-1));
    if (!bar || (rows.at(-1)?.time ?? 0) > bar.time) return { kind: "none" };
    const displayed = input.render.candles.find(row => row.time === bar.time);
    // This bucket now has a real socket trade. Keep the number of inferred
    // minutes, but a formerly estimate-only N bar is mixed from this point on.
    // A 1m bar has no other inferred minute once its own trade arrives.
    const shown = displayed?.estimate && timeframe !== "1m"
      ? { ...bar, estimate: "contains_estimated_minutes" as const, estimatedMinuteCount: displayed.estimatedMinuteCount }
      : bar;
    return { kind: "update", bar, ...deskLiveBarRender(shown, displayed, input.theme, input.market) };
  }
  if (input.render.slot.status === "appended") return { kind: "none" };
  if (!Number.isFinite(sample.price) || sample.price <= 0) return { kind: "none" };
  let baseIndex = rows.length - 1;
  let base = rows[baseIndex];
  if (!base) return { kind: "none" };
  let gate = liveSampleGateForPolicy(input.policy, input.candleAxis, sample.axis);
  let deskPlan: ReturnType<typeof planDeskAllSessionTick> | null = null;
  if (input.policy === "desk_all_sessions") {
    deskPlan = planDeskAllSessionTick(input.deskChart, rows, input.code, timeframe, {
      code: sample.code ?? "",
      price: sample.price,
      batchHigh: sample.high ?? sample.price,
      batchLow: sample.low ?? sample.price,
      tradeVolume: sample.tradeVolume ?? 0,
      accVolume: sample.accVolume ?? null,
      open: null,
      ts: sample.tsSec * 1_000,
      axis: sample.axis ?? null,
      tradeTs: sample.tradeTs ?? null,
      priceBasis: sample.priceBasis ?? null,
      requestGeneration: sample.requestGeneration ?? null,
    });
    if (deskPlan.kind !== "update") return { kind: "none" };
    baseIndex = deskPlan.rowIndex;
    base = rows[baseIndex];
    gate = "price-only";
  }
  if (gate === "drop") return { kind: "none" };
  const cur = input.held ?? base;
  const plan: LiveBarPlan = deskPlan?.kind === "update"
    ? { kind: "update" }
    : planLiveBar(cur, timeframe, sample.tradeTs ?? sample.tsSec);
  if (plan.kind === "skip") return { kind: "none" };
  const bar = plan.kind === "open" ? newLiveBar(cur, plan.time, gate === "full" ? sample : { ...sample, tradeVolume: undefined }) : mergeLiveSample(cur, timeframe, gate, sample);
  // Time never runs backwards (lightweight-charts asserts on it).
  if (bar.time < base.time) return { kind: "none" };
  const styled = deskLiveBarRender(bar, input.render.candles[baseIndex], input.theme, input.market);
  return { kind: "update", bar, ...styled };
}

/**
 * N15-R3-5 (R35-02): the chart is empty only when nothing is rendered. An
 * own-feed F / paused prefix without any official row is still a drawn bar;
 * the missing official history (and so no indicators) is a separate notice.
 */
export function deskChartEmptyState(render: DeskFormingRender): {
  chartEmpty: boolean;
  officialHistoryEmpty: boolean;
} {
  return {
    chartEmpty: render.total === 0,
    officialHistoryEmpty: render.indicatorRows.length === 0,
  };
}
