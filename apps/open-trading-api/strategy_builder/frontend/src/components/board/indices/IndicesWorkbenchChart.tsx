/**
 * 지수 워크벤치의 단일 차트 수명주기와 시리즈 조립 경계.
 *
 * 결론: 절대값 모드는 primary+primary SMA=right, 첫 comparison=left,
 * 이후 comparison=각자 overlay scale로 고정한다. 값 크기 기반 축 재배정은
 * primary 전환 때 축 의미를 뒤집으므로 기각하며 comparison SMA는 범위 밖이다.
 */
"use client";

import { useCallback, useEffect, useMemo, useRef } from "react";
import {
  CandlestickSeries,
  HistogramSeries,
  LineSeries,
  createChart,
  type IChartApi,
  type IPriceLine,
  type ISeriesApi,
  type MouseEventParams,
  type Time,
  type UTCTimestamp,
} from "lightweight-charts";
import {
  SERIES_PALETTE,
  TRADING_VIEW_THEMES,
  directionColors,
  withAlpha,
  type MarketId,
  type ThemeName,
} from "@/generated/frontend-shared/design/tokens";
import { indexMovingAverage as movingAverage } from "./index-display";
import { formatIndexTime } from "@/lib/boards/index-series";
import { assignPriceScales } from "./price-scale-assignment";
import { indexAllLogicalRange, indexRangeCount } from "./index-display";

import { toLineData, toChartRows, type LineRow, type ChartRow, type OverlayPoint } from "./overlay-points";
export { buildOverlayPoints, type OverlayPoint } from "./overlay-points";

export interface OverlaySeries {
  key: string;
  label: string;
  color: string;
  points: OverlayPoint[];
}

export type IndicesChartType = "candles" | "line";
export type IndicesChartTool = "cursor" | "horizontal-line";
export type IndicesRangePreset =
  "1D" | "5D" | "1M" | "3M" | "6M" | "YTD" | "1Y" | "5Y" | "ALL";

export type IndicesIndicatorConfig = {
  ma20: boolean;
  ma50: boolean;
  ma100: boolean;
  ma200: boolean;
  volume: boolean;
};

interface IndicesWorkbenchChartProps {
  series: OverlaySeries[];
  primaryKey?: string;
  market?: MarketId;
  chartType: IndicesChartType;
  indicators: IndicesIndicatorConfig;
  tool: IndicesChartTool;
  rangePreset: IndicesRangePreset;
  // % change from the first point — single axis. For comparing indices whose absolute
  // levels differ too much for even a secondary axis to help.
  normalize: boolean;
  // Show date on the time axis (daily/weekly/… timeframes) vs intraday time only.
  showDate?: boolean;
  clearDrawingsToken?: number;
  resetViewToken?: number;
  renderHeight?: number;
  /** 차트 테마 — 미지정 시 light. */
  theme?: ThemeName;
  onToolChange?: (tool: IndicesChartTool) => void;
  onDrawingsChange?: (count: number) => void;
  /** 왼쪽 끝 근처까지 끌면 과거 봉을 이어서 불러오도록 요청한다(데스크 차트와 같은 방식). */
  onNeedOlder?: () => void;
}

type PrimarySeries = ISeriesApi<"Candlestick"> | ISeriesApi<"Line">;

export type IndicesChartColors = {
  bg: string; panel: string; grid: string; border: string; text: string;
  strongText: string; muted: string; chipBg: string; blue: string; crosshair: string;
  ma20: string; ma50: string; ma100: string; ma200: string;
};

export function indicesChartColors(theme: ThemeName = "light"): IndicesChartColors {
  const palette = TRADING_VIEW_THEMES[theme] ?? TRADING_VIEW_THEMES.light;
  const series = SERIES_PALETTE[theme] ?? SERIES_PALETTE.light;
  return {
    ...palette,
    ma20: series.ma20,
    ma50: series.wma30,
    ma100: series.ma60,
    ma200: series.ma120,
  };
}

export type CrosshairLegendPrimary = {
  open?: number;
  high?: number;
  low?: number;
  close?: number;
  value?: number;
};

export type CrosshairLegendOverlayItem = {
  label: string;
  color: string;
  value: number;
};

export type CrosshairLegendColors = {
  muted: string;
  strongText: string;
  up: string;
  down: string;
};

/**
 * Builds crosshair legend DOM nodes strictly with `createElement` + `textContent`
 * (never `innerHTML`) so untrusted labels cannot inject HTML/scripts.
 */
export function buildCrosshairLegendNodes(
  doc: Pick<Document, "createElement">,
  input: {
    primary?: CrosshairLegendPrimary;
    forming?: boolean;
    overlays: readonly CrosshairLegendOverlayItem[];
    normalize: boolean;
    colors: CrosshairLegendColors;
  },
): HTMLElement[] {
  const nodes: HTMLElement[] = [];
  const { primary, forming, overlays, normalize, colors } = input;
  if (primary) {
    if (
      primary.open != null &&
      primary.high != null &&
      primary.low != null &&
      primary.close != null
    ) {
      const up = primary.close >= primary.open;
      if (forming) {
        const formingEl = doc.createElement("div");
        formingEl.style.color = colors.muted;
        formingEl.style.whiteSpace = "nowrap";
        formingEl.textContent = "형성 중 · 확정 전 값";
        nodes.push(formingEl);
      }
      const grid = doc.createElement("div");
      grid.style.display = "grid";
      grid.style.gridTemplateColumns = "auto 1fr";
      grid.style.gap = "0 12px";
      grid.style.color = up ? colors.up : colors.down;
      for (const [label, value] of [
        ["시가", primary.open],
        ["고가", primary.high],
        ["저가", primary.low],
        ["종가", primary.close],
      ] as const) {
        const labelEl = doc.createElement("span");
        labelEl.textContent = label;
        const valueEl = doc.createElement("b");
        valueEl.style.textAlign = "right";
        valueEl.textContent = formatSeriesValue(Number(value), normalize);
        grid.appendChild(labelEl);
        grid.appendChild(valueEl);
      }
      nodes.push(grid);
    } else if (primary.value != null) {
      const valueEl = doc.createElement("div");
      valueEl.style.color = colors.strongText;
      valueEl.style.whiteSpace = "nowrap";
      valueEl.textContent = formatSeriesValue(primary.value, normalize);
      nodes.push(valueEl);
    }
  }

  for (const item of overlays) {
    const row = doc.createElement("div");
    row.style.display = "flex";
    row.style.alignItems = "center";
    row.style.gap = "8px";
    row.style.whiteSpace = "nowrap";
    const dot = doc.createElement("span");
    dot.style.color = item.color;
    dot.textContent = "●";
    const labelEl = doc.createElement("span");
    labelEl.textContent = item.label;
    const valueEl = doc.createElement("b");
    valueEl.style.marginLeft = "auto";
    valueEl.style.color = colors.strongText;
    valueEl.textContent = formatSeriesValue(item.value, normalize);
    row.appendChild(dot);
    row.appendChild(labelEl);
    row.appendChild(valueEl);
    nodes.push(row);
  }
  return nodes;
}

export function indicesMovingAverageDefinitions(theme: ThemeName = "light"): {
  key: keyof Omit<IndicesIndicatorConfig, "volume">;
  label: string;
  period: number;
  color: string;
}[] {
  const colors = indicesChartColors(theme);
  return [
    { key: "ma20", label: "이동평균 20", period: 20, color: colors.ma20 },
    { key: "ma50", label: "이동평균 50", period: 50, color: colors.ma50 },
    { key: "ma100", label: "이동평균 100", period: 100, color: colors.ma100 },
    { key: "ma200", label: "이동평균 200", period: 200, color: colors.ma200 },
  ];
}

function formatSeriesValue(value: number, normalize: boolean) {
  if (normalize) return `${value >= 0 ? "+" : ""}${value.toFixed(2)}%`;
  return value.toLocaleString(undefined, {
    maximumFractionDigits: Math.abs(value) >= 100 ? 2 : 4,
  });
}

/** 형성 중 봉은 속을 비운 윤곽만 그려 확정 봉과 구분한다(값은 그대로). */
function candleData(rows: ChartRow[], direction: { up: string; down: string }) {
  return rows.map((row) => ({
    time: row.time,
    open: row.open,
    high: row.high,
    low: row.low,
    close: row.close,
    ...(row.forming
      ? (() => {
          const tone = row.close >= row.open ? direction.up : direction.down;
          return { color: withAlpha(tone, 0.15), borderColor: tone, wickColor: tone };
        })()
      : {}),
  }));
}

function hasOhlc(point: OverlayPoint) {
  return (
    Number.isFinite(point.open) &&
    Number.isFinite(point.high) &&
    Number.isFinite(point.low) &&
    Number.isFinite(point.close ?? point.value)
  );
}


function latestValue(row: ChartRow | LineRow | undefined) {
  return row ? ("close" in row ? row.close : row.value) : null;
}

export function IndicesWorkbenchChart({
  series,
  primaryKey,
  market = "kr",
  chartType,
  indicators,
  tool,
  rangePreset,
  normalize,
  showDate = false,
  clearDrawingsToken = 0,
  resetViewToken = 0,
  renderHeight,
  theme = "light",
  onToolChange,
  onDrawingsChange,
  onNeedOlder,
}: IndicesWorkbenchChartProps) {
  const onNeedOlderRef = useRef(onNeedOlder);
  useEffect(() => { onNeedOlderRef.current = onNeedOlder; }, [onNeedOlder]);
  // 과거 봉 요청 시점의 보이는 범위 — 앞쪽에 봉이 붙으면 같은 시각 구간을 계속 보여 주기 위해 쓴다.
  const olderRequestRangeRef = useRef<{ from: number; to: number } | null>(null);
  const priorDataRef = useRef<{ key: string; first: number; last: number; length: number } | null>(null);
  const containerRef = useRef<HTMLDivElement | null>(null);
  const legendRef = useRef<HTMLDivElement | null>(null);
  const chartRef = useRef<IChartApi | null>(null);
  const primarySeriesRef = useRef<PrimarySeries | null>(null);
  const volumeSeriesRef = useRef<ISeriesApi<"Histogram"> | null>(null);
  const priceLinesRef = useRef<IPriceLine[]>([]);
  const drawingLevelsRef = useRef<number[]>([]);
  const lineSeriesMapRef = useRef<Map<string, ISeriesApi<"Line">>>(new Map());
  const metaRef = useRef<Map<string, { label: string; color: string }>>(
    new Map(),
  );
  const normalizeRef = useRef(normalize);
  const colors = useMemo(() => indicesChartColors(theme), [theme]);
  const colorsRef = useRef(colors);
  const directionRef = useRef(directionColors(theme, market));
  const toolRef = useRef(tool);
  const latestRowCountRef = useRef(0);
  const latestTimesRef = useRef<number[]>([]);
  /** 확정 전(진행 중) 기간 봉의 시각 — 툴팁에서 확정 봉과 구분해 밝힌다. */
  const formingTimesRef = useRef<Set<number>>(new Set());
  const lastFitKeyRef = useRef("");
  // 시리즈 "구조"(종류/옵션에 구워지는 값들)의 시그니처. 구조가 그대로면 5초
  // 데이터 갱신 때 시리즈를 파괴/재생성하지 않고 setData만 호출해 팬/줌·그린
  // 수평선을 유지한다. 구조가 바뀌면 기존과 동일하게 전체 재생성한다.
  const seriesStructureKeyRef = useRef("");
  const renderHeightRef = useRef(renderHeight);
  const onToolChangeRef = useRef(onToolChange);
  const onDrawingsChangeRef = useRef(onDrawingsChange);

  const primary = useMemo(
    () => primaryKey ? series.find((item) => item.key === primaryKey) ?? null : series[0] ?? null,
    [primaryKey, series],
  );
  const priceScales = useMemo(
    () =>
      assignPriceScales(
        series.map((item) => item.key),
        primary?.key ?? null,
        normalize,
      ),
    [normalize, primary?.key, series],
  );
  const priceScaleDebug = useMemo(
    () => JSON.stringify(Object.fromEntries(priceScales)),
    [priceScales],
  );

  useEffect(() => {
    normalizeRef.current = normalize;
  }, [normalize]);

  useEffect(() => {
    colorsRef.current = colors;
    directionRef.current = directionColors(theme, market);
  }, [colors, theme, market]);

  useEffect(() => {
    renderHeightRef.current = renderHeight;
  }, [renderHeight]);

  useEffect(() => {
    toolRef.current = tool;
  }, [tool]);

  useEffect(() => {
    onToolChangeRef.current = onToolChange;
    onDrawingsChangeRef.current = onDrawingsChange;
  }, [onToolChange, onDrawingsChange]);

  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;
    const initialColors = colorsRef.current;
    const initialRect = el.getBoundingClientRect();
    const chart = createChart(el, {
      width: Math.max(1, Math.floor(initialRect.width || el.clientWidth || 1)),
      height: Math.max(
        1,
        Math.floor(
          initialRect.height ||
            el.clientHeight ||
            renderHeightRef.current ||
            540,
        ),
      ),
      layout: {
        background: { color: initialColors.bg },
        fontFamily:
          "-apple-system, BlinkMacSystemFont, 'Trebuchet MS', Roboto, Ubuntu, sans-serif",
        textColor: initialColors.text,
        attributionLogo: false,
      },
      grid: {
        vertLines: { color: initialColors.grid },
        horzLines: { color: initialColors.grid },
      },
      trackingMode: { exitMode: 1 },
      handleScroll: {
        mouseWheel: true,
        pressedMouseMove: true,
        horzTouchDrag: true,
        vertTouchDrag: false,
      },
      handleScale: {
        axisPressedMouseMove: true,
        mouseWheel: true,
        pinch: true,
      },
      rightPriceScale: {
        borderVisible: false,
        visible: true,
        entireTextOnly: true,
        scaleMargins: { top: 0.12, bottom: 0.24 },
      },
      leftPriceScale: {
        borderVisible: false,
        visible: false,
        entireTextOnly: true,
        scaleMargins: { top: 0.12, bottom: 0.24 },
      },
      timeScale: {
        borderVisible: false,
        lockVisibleTimeRangeOnResize: true,
        barSpacing: 8,
        minBarSpacing: 2,
        rightOffset: 10,
        timeVisible: true,
        secondsVisible: false,
      },
      crosshair: {
        mode: 0,
        vertLine: {
          color: initialColors.crosshair,
          labelBackgroundColor: initialColors.blue,
          style: 3,
          width: 1,
        },
        horzLine: {
          color: initialColors.crosshair,
          labelBackgroundColor: initialColors.blue,
          style: 3,
          width: 1,
        },
      },
      localization: {
        priceFormatter: (price: number) =>
          formatSeriesValue(price, normalizeRef.current),
      },
    });
    chartRef.current = chart;
    const lineSeriesMap = lineSeriesMapRef.current;
    const metaMap = metaRef.current;

    const resizeObserver = new ResizeObserver((entries) => {
      const entry = entries[0];
      if (!entry) return;
      const { width, height } = entry.contentRect;
      if (width > 0 && height > 0) {
        chart.resize(Math.floor(width), Math.floor(height));
      }
    });
    resizeObserver.observe(el);

    const handleClick = (param: MouseEventParams<Time>) => {
      if (toolRef.current !== "horizontal-line") return;
      if (!param.point || !primarySeriesRef.current) return;
      const price = primarySeriesRef.current.coordinateToPrice(param.point.y);
      if (price == null || !Number.isFinite(price)) return;
      drawingLevelsRef.current = [...drawingLevelsRef.current, price];
      const line = primarySeriesRef.current.createPriceLine({
        price,
        color: colorsRef.current.blue,
        lineWidth: 2,
        lineStyle: 2,
        axisLabelVisible: true,
        title: formatSeriesValue(price, normalizeRef.current),
      });
      priceLinesRef.current.push(line);
      onDrawingsChangeRef.current?.(drawingLevelsRef.current.length);
      onToolChangeRef.current?.("cursor");
    };

    chart.subscribeClick(handleClick);

    chart.subscribeCrosshairMove((param) => {
      const legend = legendRef.current;
      if (!legend) return;
      const C = colorsRef.current;
      if (param.time == null) {
        legend.style.display = "none";
        return;
      }
      const primarySeries = primarySeriesRef.current;
      const primaryData = primarySeries
        ? (param.seriesData.get(primarySeries) as CrosshairLegendPrimary | undefined)
        : undefined;
      const overlays: CrosshairLegendOverlayItem[] = [];
      for (const [key, lineSeries] of lineSeriesMapRef.current) {
        const data = param.seriesData.get(lineSeries) as { value?: number } | undefined;
        if (data?.value == null) continue;
        const meta = metaRef.current.get(key);
        overlays.push({
          label: meta?.label ?? key,
          color: meta?.color ?? C.muted,
          value: data.value,
        });
      }
      const nodes = buildCrosshairLegendNodes(legend.ownerDocument, {
        primary: primaryData,
        forming: formingTimesRef.current.has(Number(param.time)),
        overlays,
        normalize: normalizeRef.current,
        colors: {
          muted: C.muted,
          strongText: C.strongText,
          up: directionRef.current.up,
          down: directionRef.current.down,
        },
      });
      legend.replaceChildren(...nodes);
      legend.style.display = nodes.length ? "block" : "none";
    });

    // 처음 화면 맞춤(fitContent)만으로는 과거 봉을 요청하지 않는다 — 사용자가 끌거나 휠을 돌린 뒤에만.
    let userMoved = false;
    const armOlder = () => { userMoved = true; };
    el.addEventListener("pointerdown", armOlder);
    el.addEventListener("wheel", armOlder, { passive: true });
    const handleVisibleRange = (range: { from: number; to: number } | null) => {
      if (!userMoved || !range || range.from > 10 || !onNeedOlderRef.current) return;
      olderRequestRangeRef.current = { from: range.from, to: range.to };
      onNeedOlderRef.current();
    };
    chart.timeScale().subscribeVisibleLogicalRangeChange(handleVisibleRange);

    return () => {
      el.removeEventListener("pointerdown", armOlder);
      el.removeEventListener("wheel", armOlder);
      chart.timeScale().unsubscribeVisibleLogicalRangeChange(handleVisibleRange);
      resizeObserver.disconnect();
      chart.unsubscribeClick(handleClick);
      chart.remove();
      chartRef.current = null;
      primarySeriesRef.current = null;
      volumeSeriesRef.current = null;
      priceLinesRef.current = [];
      lineSeriesMap.clear();
      metaMap.clear();
      // 차트 인스턴스가 사라졌으므로 다음 마운트에서는 반드시 재생성 경로를 타야 한다.
      seriesStructureKeyRef.current = "";
    };
  }, []);

  useEffect(() => {
    const chart = chartRef.current;
    if (chart) {
      chart.applyOptions({
        localization: { timeFormatter: (time: Time) => typeof time === "number" ? formatIndexTime(time, showDate, market === "us" ? "us" : "kr") : String(time) },
        timeScale: { timeVisible: !showDate, secondsVisible: false, tickMarkFormatter: (time: Time) => typeof time === "number" ? formatIndexTime(time, showDate, market === "us" ? "us" : "kr") : String(time) },
      });
    }
  }, [showDate, market]);

  useEffect(() => {
    const chart = chartRef.current;
    if (!chart) return;
    const next = indicesChartColors(theme);
    colorsRef.current = next;
    chart.applyOptions({
      layout: { background: { color: next.bg }, textColor: next.text },
      grid: { vertLines: { color: next.grid }, horzLines: { color: next.grid } },
      crosshair: {
        vertLine: { color: next.crosshair, labelBackgroundColor: next.blue },
        horzLine: { color: next.crosshair, labelBackgroundColor: next.blue },
      },
    });
    for (const line of priceLinesRef.current) line.applyOptions({ color: next.blue });
  }, [theme]);

  const applyPresetRange = useCallback((chart: IChartApi, preset: IndicesRangePreset) => {
    const timeScale = chart.timeScale();
    if (preset === "ALL") {
      const width = timeScale.width() || containerRef.current?.clientWidth || 0;
      const range = indexAllLogicalRange(latestRowCountRef.current, width);
      if (range) timeScale.setVisibleLogicalRange(range);
      else timeScale.fitContent();
      return;
    }
    const count = indexRangeCount(latestTimesRef.current, preset);
    if (count > 0) {
      timeScale.setVisibleLogicalRange({
        from: Math.max(0, latestRowCountRef.current - count) - 0.5,
        to: latestRowCountRef.current - 0.5,
      });
    }
  }, []);

  useEffect(() => {
    const chart = chartRef.current;
    if (!chart) return;
    applyPresetRange(chart, rangePreset);
  }, [rangePreset, applyPresetRange]);

  useEffect(() => {
    const chart = chartRef.current;
    if (!chart) return;
    applyPresetRange(chart, rangePreset);
  }, [resetViewToken, rangePreset, applyPresetRange]);

  useEffect(() => {
    if (clearDrawingsToken <= 0) return;
    const primarySeries = primarySeriesRef.current;
    if (primarySeries) {
      for (const line of priceLinesRef.current) {
        primarySeries.removePriceLine(line);
      }
    }
    drawingLevelsRef.current = [];
    priceLinesRef.current = [];
    onDrawingsChangeRef.current?.(0);
  }, [clearDrawingsToken]);

  useEffect(() => {
    const chart = chartRef.current;
    if (!chart) return;

    const hasPrimaryCandles = Boolean(
      primary?.points.some(hasOhlc) && chartType === "candles" && !normalize,
    );
    const primaryRows = primary ? toChartRows(primary.points, normalize) : [];
    formingTimesRef.current = new Set(primaryRows.filter(row => row.forming).map(row => Number(row.time)));
    const primaryLineData = primary
      ? toLineData(primary.points, normalize)
      : [];
    // Lightweight Charts logical positions use the union of all series times.
    latestTimesRef.current = [...new Set(series.flatMap(item => item.points.map(point => Number(point.time))))].sort((a, b) => a - b);
    latestRowCountRef.current = latestTimesRef.current.length;

    const primaryData: ChartRow[] | LineRow[] = hasPrimaryCandles
      ? primaryRows
      : primaryLineData;

    const comparisonSeries = series.filter((item) => item.key !== primary?.key);
    const usesLeft = [...priceScales.values()].some(
      (scaleId) => scaleId === "left",
    );
    const leftAxisSeries = series.find(
      (item) => priceScales.get(item.key) === "left",
    );
    const C = indicesChartColors(theme);
    const maDefinitions = indicesMovingAverageDefinitions(theme);
    const activeMas =
      primaryRows.length > 0
        ? maDefinitions.filter((ma) => indicators[ma.key])
        : [];
    const volumeActive =
      indicators.volume && !normalize && primaryRows.length > 0;
    const direction = directionColors(theme, market);

    // 시리즈 생성 시점 옵션에 구워지는 값 전부의 시그니처. 이 값이 그대로면
    // 시리즈 구성(종류·색·라벨·축·지표 구성)이 완전히 동일하다는 뜻이므로
    // setData만으로 갱신할 수 있다.
    const structureKey = JSON.stringify({
      primary: primary
        ? { key: primary.key, label: primary.label, color: primary.color }
        : null,
      candles: hasPrimaryCandles,
      chartType,
      normalize,
      comparisons: comparisonSeries.map((item) => [
        item.key,
        item.label,
        item.color,
        priceScales.get(item.key) ?? "right",
      ]),
      mas: activeMas.map((ma) => ma.key),
      volume: volumeActive,
      market,
      theme,
    });

    const canReuse =
      structureKey === seriesStructureKeyRef.current &&
      (primary == null) === (primarySeriesRef.current == null) &&
      (!volumeActive || volumeSeriesRef.current != null);

    if (canReuse) {
      // 구조 동일(5초 데이터 리프레시 등) — 기존 시리즈에 새 데이터만 반영해
      // 팬/줌 상태와 이미 그린 수평선을 그대로 보존한다.
      const primarySeries = primarySeriesRef.current;
      if (primarySeries) {
        if (hasPrimaryCandles) {
          (primarySeries as ISeriesApi<"Candlestick">).setData(
            candleData(primaryRows, direction),
          );
        } else {
          (primarySeries as ISeriesApi<"Line">).setData(primaryLineData);
        }
      }
      for (const item of comparisonSeries) {
        lineSeriesMapRef.current
          .get(item.key)
          ?.setData(toLineData(item.points, normalize));
      }
      for (const ma of activeMas) {
        lineSeriesMapRef.current
          .get(ma.key)
          ?.setData(movingAverage(primaryRows, ma.period));
      }
      if (volumeActive) {
        volumeSeriesRef.current?.setData(
          primaryRows.flatMap((row) => row.volume == null ? [] : [{
            time: row.time,
            value: row.volume,
            color:
              row.close >= row.open
                ? withAlpha(direction.up, 0.35)
                : withAlpha(direction.down, 0.35),
          }]),
        );
      }
    } else {
      seriesStructureKeyRef.current = structureKey;

      if (primarySeriesRef.current) {
        chart.removeSeries(primarySeriesRef.current);
        primarySeriesRef.current = null;
      }
      if (volumeSeriesRef.current) {
        chart.removeSeries(volumeSeriesRef.current);
        volumeSeriesRef.current = null;
      }
      for (const lineSeries of lineSeriesMapRef.current.values()) {
        chart.removeSeries(lineSeries);
      }
      lineSeriesMapRef.current.clear();
      metaRef.current.clear();
      priceLinesRef.current = [];

      if (primary && hasPrimaryCandles) {
        const candleSeries = chart.addSeries(CandlestickSeries, {
          upColor: direction.up,
          downColor: direction.down,
          borderUpColor: direction.up,
          borderDownColor: direction.down,
          wickUpColor: direction.up,
          wickDownColor: direction.down,
          lastValueVisible: true,
          priceLineVisible: true,
          priceLineColor: primary.color,
          priceLineStyle: 2,
          priceScaleId: "right",
          title: primary.label,
        });
        candleSeries.setData(
          candleData(primaryRows, direction),
        );
        primarySeriesRef.current = candleSeries;
      } else if (primary) {
        const primaryLine = chart.addSeries(LineSeries, {
          pointMarkersVisible: true,
          pointMarkersRadius: 2,
          color: primary.color,
          crosshairMarkerBorderColor: C.bg,
          crosshairMarkerBorderWidth: 2,
          crosshairMarkerRadius: 4,
          crosshairMarkerVisible: true,
          lastValueVisible: true,
          lineWidth: 2,
          priceLineColor: primary.color,
          priceLineStyle: 2,
          priceLineVisible: true,
          priceScaleId: "right",
          title: primary.label,
        });
        primaryLine.setData(primaryLineData);
        primarySeriesRef.current = primaryLine;
      }

      if (primarySeriesRef.current) {
        for (const level of drawingLevelsRef.current) {
          priceLinesRef.current.push(
            primarySeriesRef.current.createPriceLine({
              price: level,
              color: C.blue,
              lineWidth: 2,
              lineStyle: 2,
              axisLabelVisible: true,
              title: formatSeriesValue(level, normalize),
            }),
          );
        }
      }

      for (const item of comparisonSeries) {
        const scaleId = priceScales.get(item.key) ?? "right";
        const lineSeries = chart.addSeries(LineSeries, {
          pointMarkersVisible: true,
          pointMarkersRadius: 2,
          color: item.color,
          crosshairMarkerBorderColor: C.bg,
          crosshairMarkerBorderWidth: 2,
          crosshairMarkerRadius: 4,
          crosshairMarkerVisible: true,
          lastValueVisible: true,
          lineWidth: 2,
          priceScaleId: scaleId,
          priceLineColor: item.color,
          priceLineStyle: 2,
          priceLineVisible: true,
          title: item.label,
        });
        lineSeries.setData(toLineData(item.points, normalize));
        if (scaleId !== "right" && scaleId !== "left") {
          chart.priceScale(scaleId).applyOptions({ autoScale: true });
        }
        lineSeriesMapRef.current.set(item.key, lineSeries);
        metaRef.current.set(item.key, { label: item.label, color: item.color });
      }

      for (const ma of activeMas) {
        const maSeries = chart.addSeries(LineSeries, {
          pointMarkersVisible: true,
          pointMarkersRadius: 2,
          color: ma.color,
          lineWidth: ma.period >= 100 ? 1 : 2,
          priceLineVisible: false,
          lastValueVisible: false,
          crosshairMarkerVisible: false,
          priceScaleId: "right",
          title: ma.label,
        });
        maSeries.setData(movingAverage(primaryRows, ma.period));
        lineSeriesMapRef.current.set(ma.key, maSeries);
        metaRef.current.set(ma.key, { label: ma.label, color: ma.color });
      }

      if (volumeActive) {
        const volume = chart.addSeries(HistogramSeries, {
          priceFormat: {
            type: "volume",
          },
          priceScaleId: "",
          lastValueVisible: false,
          priceLineVisible: false,
        });
        volume.setData(
          primaryRows.flatMap((row) => row.volume == null ? [] : [{
            time: row.time,
            value: row.volume,
            color:
              row.close >= row.open
                ? withAlpha(direction.up, 0.35)
                : withAlpha(direction.down, 0.35),
          }]),
        );
        volumeSeriesRef.current = volume;
        chart.priceScale("").applyOptions({
          scaleMargins: { top: 0.82, bottom: 0 },
        });
      }
    }

    chart.priceScale("right").applyOptions({
      visible: true,
      textColor: normalize ? C.text : (primary?.color ?? C.text),
    });
    chart.priceScale("left").applyOptions({
      visible: usesLeft && !normalize,
      textColor: leftAxisSeries?.color ?? C.text,
    });
    const fitKey = [
      primary?.key ?? "",
      chartType,
      normalize ? "pct" : "abs",
      rangePreset,
      primaryData.at(0)?.time ?? "",
      primaryData.length,
    ].join(":");
    // 같은 지수의 앞쪽(과거)에 봉이 붙은 경우: 처음으로 되돌리지 않고 보던 구간을 그대로 유지한다.
    const prior = priorDataRef.current;
    const nowFirst = Number(primaryData.at(0)?.time ?? 0);
    const nowLast = Number(primaryData.at(-1)?.time ?? 0);
    priorDataRef.current = primaryData.length ? { key: primary?.key ?? "", first: nowFirst, last: nowLast, length: primaryData.length } : null;
    const requested = olderRequestRangeRef.current;
    if (prior && requested && primaryData.length > prior.length && prior.key === (primary?.key ?? "") && nowLast === prior.last && nowFirst < prior.first) {
      const added = primaryData.length - prior.length;
      olderRequestRangeRef.current = null;
      lastFitKeyRef.current = fitKey;
      chart.timeScale().setVisibleLogicalRange({ from: requested.from + added, to: requested.to + added });
    } else if (primaryData.length > 0 && fitKey !== lastFitKeyRef.current) {
      lastFitKeyRef.current = fitKey;
      applyPresetRange(chart, rangePreset);
    }
  }, [
    series,
    primary,
    chartType,
    indicators,
    normalize,
    rangePreset,
    market,
    theme,
    priceScales,
    applyPresetRange,
  ]);

  const latestRows = useMemo(() => {
    const rows: {
      key: string;
      label: string;
      color: string;
      value: number;
      isPrimary: boolean;
      pointCount: number;
      firstTime?: UTCTimestamp;
      lastTime?: UTCTimestamp;
    }[] = [];
    for (const item of series) {
      const data = toLineData(item.points, normalize);
      const value = latestValue(data.at(-1));
      if (value == null || !Number.isFinite(value)) continue;
      rows.push({
        key: item.key,
        label: item.label,
        color: item.color,
        value,
        isPrimary: item.key === primary?.key,
        pointCount: data.length,
        firstTime: data[0]?.time,
        lastTime: data.at(-1)?.time,
      });
    }
    return rows.sort((a, b) => Number(b.isPrimary) - Number(a.isPrimary));
  }, [series, normalize, primary?.key]);

  return (
    <div
      className="ds-indices-chart relative w-full overflow-hidden"
      data-left-axis-color={
        series.find((item) => priceScales.get(item.key) === "left")?.color ?? ""
      }
      data-price-scales={priceScaleDebug}
      data-right-axis-color={
        normalize ? colors.text : (primary?.color ?? colors.text)
      }
      style={{ height: renderHeight ?? 540, background: colors.bg }}
    >
      <div ref={containerRef} className="h-full w-full" />
      <div
        ref={legendRef}
        className="pointer-events-none absolute left-3 top-12 z-20 rounded-sm border px-3 py-2 text-[11px] leading-5 shadow-xl"
        style={{ display: "none", width: 260, maxWidth: "calc(100% - 24px)", borderColor: colors.border, background: colors.bg, color: colors.text }}
      />
      {latestRows.length > 0 ? (
        <div className="pointer-events-none absolute top-3 z-10 flex max-w-[calc(100%-152px)] flex-wrap gap-x-4 gap-y-1 text-[11px] font-medium" style={{ color: colors.text, left: !normalize && [...priceScales.values()].includes("left") ? 76 : 12 }}>
          {latestRows.slice(0, 10).map((item) => (
            <span
              key={item.key}
              className="inline-flex items-center gap-1.5"
              data-price-scale={priceScales.get(item.key) ?? "right"}
              data-series-color={item.color}
              data-series-key={item.key}
              data-series-point-count={item.pointCount}
              data-series-first-time={item.firstTime}
              data-series-last-time={item.lastTime}
            >
              <span
                className="h-1.5 w-1.5 rounded-full"
                style={{ background: item.color }}
              />
              <span>{item.label}</span>
              <span style={{ color: colors.strongText }}>
                {formatSeriesValue(item.value, normalize)}
              </span>
            </span>
          ))}
        </div>
      ) : null}
      {tool === "horizontal-line" ? (
        <div className="pointer-events-none absolute left-3 top-12 z-10 rounded-sm border px-3 py-1.5 text-xs" style={{ borderColor: colors.blue, background: colors.panel, color: colors.text }}>
          수평선 모드
        </div>
      ) : null}
      {series.length === 0 ? (
        <div className="pointer-events-none absolute inset-0 flex items-center justify-center text-sm" style={{ color: colors.muted }}>
          선택한 조건의 차트 데이터가 없습니다.
        </div>
      ) : null}
      <div className="pointer-events-none absolute bottom-5 left-4 text-lg font-bold text-white/90">
        TradingView
      </div>
    </div>
  );
}
