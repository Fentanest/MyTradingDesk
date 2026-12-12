"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import {
  CandlestickSeries,
  HistogramSeries,
  createChart,
  createSeriesMarkers,
  LineStyle,
  type IChartApi,
  type IPriceLine,
  type ISeriesApi,
  type ISeriesMarkersPluginApi,
  type SeriesMarker,
  type Time,
} from "lightweight-charts";
import { Loader2 } from "@/generated/frontend-shared/ui/icons";
import {
  DESIGN_TOKENS,
  candleSeriesOptions,
  chartThemeOptions,
  directionColors,
} from "@/generated/frontend-shared/design/tokens";
import { getDeskHistorySeries } from "@/lib/api/desk-history";
import { US_CHART_HTTP_TIMEOUT_MS, withDeskRequestTimeout } from "@/components/markets/shared/desk/live/request-timeout";
import type { DeskCandle } from "@/components/markets/shared/desk/types";
import {
  WATCH_BOT_CHART_INPUTS,
  filterWatchBotChartCandles,
  normalizeWatchBotChartPeriod,
  watchBotFillMarkers,
  watchBotPeriodMinutes,
  type WatchBotChartPeriod,
  type WatchBotPriceLine,
} from "@/lib/watch-bot/stock-chart";
import type { WatchBotFill } from "@/types/watch-bot";

type Period = WatchBotChartPeriod;
const PERIODS: Array<[Period, string]> = [
  ["1m", "1분"],
  ["3m", "3분"],
  ["5m", "5분"],
  ["15m", "15분"],
  ["30m", "30분"],
  ["60m", "60분"],
  ["D", "일봉"],
  ["W", "주봉"],
  ["M", "월봉"],
];
export function WatchBotStockChart({
  code,
  market,
  exchange,
  session,
  theme,
  fills,
  signalTimeframe,
  priceLines = [],
}: {
  code: string;
  market: "kr" | "us";
  exchange?: string;
  session: string;
  theme: "light" | "dark";
  fills: WatchBotFill[];
  signalTimeframe?: string;
  priceLines?: WatchBotPriceLine[];
}) {
  const containerRef = useRef<HTMLDivElement>(null);
  const chartRef = useRef<IChartApi | null>(null);
  const candleRef = useRef<ISeriesApi<"Candlestick"> | null>(null);
  const volumeRef = useRef<ISeriesApi<"Histogram"> | null>(null);
  const markersRef = useRef<ISeriesMarkersPluginApi<Time> | null>(null);
  const fillsRef = useRef(fills);
  const candlesRef = useRef<DeskCandle[]>([]);
  const input = WATCH_BOT_CHART_INPUTS[market];
  const priceLineRefs = useRef<IPriceLine[]>([]);
  const priceLinesRef = useRef(priceLines);
  priceLinesRef.current = priceLines;
  const lineKey = priceLines.map(line => `${line.kind}:${line.price}:${line.label}`).join("|");
  const [period, setPeriod] = useState<Period>(() => normalizeWatchBotChartPeriod(signalTimeframe));
  const [venue, setVenue] = useState(session);
  const usSessionRef = useRef("all");
  const [usSession, setUsSession] = useState("all");
  const [showLines, setShowLines] = useState(true);
  const [excluded, setExcluded] = useState(0);
  const minuteMode = watchBotPeriodMinutes(period) > 0;
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const shownRef = useRef<DeskCandle[]>([]);
  const applyMarkers = useCallback(() => {
    const target = markersRef.current;
    if (!target) return;
    const colors = directionColors(theme, market);
    const markers: SeriesMarker<Time>[] = watchBotFillMarkers(fillsRef.current, shownRef.current, market, period).map(marker => ({
      time: marker.time as Time,
      position: marker.buy ? "belowBar" : "aboveBar",
      color: marker.buy ? colors.up : colors.down,
      shape: marker.buy ? "arrowUp" : "arrowDown",
      text: marker.text,
    }));
    target.setMarkers(markers);
  }, [market, period, theme]);

  const applyPriceLines = useCallback(() => {
    const series = candleRef.current;
    for (const line of priceLineRefs.current) {
      try { series?.removePriceLine(line); } catch { /* series already replaced */ }
    }
    priceLineRefs.current = [];
    if (!series || !showLines) return;
    priceLineRefs.current = priceLinesRef.current.map(line => series.createPriceLine({
      price: line.price,
      title: line.label,
      color: line.kind === "stop" ? directionColors(theme, market).down
        : line.kind === "take" ? directionColors(theme, market).up : DESIGN_TOKENS[theme].inkFaint,
      lineWidth: 1,
      lineStyle: line.kind === "avg" ? LineStyle.Solid : LineStyle.Dashed,
      axisLabelVisible: true,
    }));
  }, [market, showLines, theme]);

  /** Filters by US session, draws bars/volume in the market zone, then markers and base lines. Returns bars shown. */
  const applyCandles = useCallback((candles: DeskCandle[]) => {
    const filtered = filterWatchBotChartCandles(candles, market, period, usSessionRef.current);
    shownRef.current = filtered.candles;
    setExcluded(filtered.excludedUnconfirmed);
    const minute = watchBotPeriodMinutes(period) > 0;
    const zone = WATCH_BOT_CHART_INPUTS[market].zone;
    const fmt = (time: Time, options: Intl.DateTimeFormatOptions) =>
      typeof time === "number" ? new Intl.DateTimeFormat("ko-KR", { timeZone: zone, hour12: false, ...options }).format(new Date(time * 1000)) : String(time);
    chartRef.current?.applyOptions({
      localization: minute ? { timeFormatter: (time: Time) => fmt(time, { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit" }) } : {},
      timeScale: {
        timeVisible: minute,
        tickMarkFormatter: minute ? (time: Time) => fmt(time, { hour: "2-digit", minute: "2-digit" }) : undefined,
      },
    });
    const colors = directionColors(theme, market);
    const at = (row: DeskCandle) => (minute ? row.time : new Date(row.time * 1000).toISOString().slice(0, 10)) as Time;
    candleRef.current?.setData(filtered.candles.map(row => ({
      time: at(row), open: row.open, high: row.high, low: row.low, close: row.close,
    })));
    volumeRef.current?.setData(filtered.candles.map(row => ({
      time: at(row), value: row.volume, color: `${row.close >= row.open ? colors.up : colors.down}59`,
    })));
    applyMarkers();
    applyPriceLines();
    if (filtered.candles.length) chartRef.current?.timeScale().fitContent();
    return filtered.candles.length;
  }, [applyMarkers, applyPriceLines, market, period, theme]);

  useEffect(() => {
    applyPriceLines();
  }, [applyPriceLines, lineKey]);

  useEffect(() => {
    fillsRef.current = fills;
    applyMarkers();
  }, [applyMarkers, fills]);

  useEffect(() => {
    const element = containerRef.current;
    if (!element) return;
    const chart = createChart(element, {
      autoSize: true,
      ...chartThemeOptions(theme),
      trackingMode: { exitMode: 1 },
      handleScroll: { horzTouchDrag: true, vertTouchDrag: false },
      handleScale: { pinch: true },
    });
    chartRef.current = chart;
    candleRef.current = chart.addSeries(
      CandlestickSeries,
      { ...candleSeriesOptions(theme, market), priceFormat: { type: "price", precision: input.precision, minMove: 10 ** -input.precision } },
    );
    volumeRef.current = chart.addSeries(
      HistogramSeries,
      {
        color: DESIGN_TOKENS[theme].inkFaint,
        priceFormat: { type: "volume" },
        priceScaleId: "vol",
      },
      1,
    );
    volumeRef.current
      .priceScale()
      .applyOptions({ scaleMargins: { top: 0.82, bottom: 0 } });
    markersRef.current = createSeriesMarkers(candleRef.current, []);
    return () => {
      priceLineRefs.current = [];
      chart.remove();
      chartRef.current = null;
      candleRef.current = null;
      volumeRef.current = null;
      markersRef.current = null;
    };
  }, [market, input.precision, theme]);

  useEffect(() => {
    let active = true;
    const controller = new AbortController();
    const load = async () => {
      setLoading(true);
      setError(null);
      try {
        const { candles } = await withDeskRequestTimeout(controller.signal, signal => getDeskHistorySeries({
          code, market, exchange, session: venue, timeframe: period,
          before: period.endsWith("m") ? Math.floor(Date.now() / 1000) + 60 : Math.floor(Date.now() / 86_400_000 + 1) * 86_400,
        }, { signal }), US_CHART_HTTP_TIMEOUT_MS);
        if (!active) return;
        candlesRef.current = candles;
        if (!applyCandles(candles)) setError("선택한 기간·세션의 차트 데이터가 없습니다.");
      } catch {
        if (active)
          setError("차트를 불러오지 못했습니다.");
      } finally {
        if (active) setLoading(false);
      }
    };
    void load();
    return () => {
      active = false;
      controller.abort();
    };
  }, [applyCandles, code, market, exchange, period, venue, theme]);

  return (
    <div>
      <div className="ds-row" style={{ flexWrap: "wrap", marginBottom: 8 }}>
        {PERIODS.map(([key, label]) => (
          <button
            key={key}
            type="button"
            className={`ds-btn ds-btn--sm ${period === key ? "ds-btn--primary" : "ds-btn--utility"}`}
            onClick={() => setPeriod(key)}
          >
            {label}
          </button>
        ))}
        {priceLines.length > 0 ? (
          <button
            type="button"
            aria-pressed={showLines}
            className={`ds-btn ds-btn--sm ${showLines ? "ds-btn--primary" : "ds-btn--utility"}`}
            onClick={() => setShowLines(value => !value)}
          >
            기준선 표시
          </button>
        ) : null}
        {excluded > 0 ? <span className="ds-caption">세션 미확인 {excluded}봉 제외</span> : null}
        {input.sessions.length > 0 && !(market === "us" && !minuteMode) ? <span
          aria-hidden
          style={{ width: 1, height: 24, background: "var(--ds-border)" }}
        /> : null}
        {(market === "us" && !minuteMode ? [] : input.sessions).map(([key, label]) => (
          <button
            key={key}
            type="button"
            className={`ds-btn ds-btn--sm ${(market === "us" ? usSession : venue) === key ? "ds-btn--primary" : "ds-btn--utility"}`}
            onClick={() => {
              if (market !== "us") { setVenue(key); return; }
              usSessionRef.current = key;
              setUsSession(key);
              applyCandles(candlesRef.current);
            }}
            title="세션별 종가·거래량을 분리 조회합니다."
          >
            {label}
          </button>
        ))}
        {loading ? (
          <span role="status" className="ds-row ds-caption">
            <Loader2 className="ds-icon ds-icon--sm" aria-label="차트 조회 중" />
            가격 차트를 불러오는 중입니다.
          </span>
        ) : null}
      </div>
      <div style={{ position: "relative", height: 390 }}>
        <div ref={containerRef} style={{ height: "100%" }} />
        {error ? (
          <div
            className="ds-empty"
            style={{
              position: "absolute",
              inset: 0,
              display: "grid",
              placeItems: "center",
            }}
          >
            {error}
          </div>
        ) : null}
      </div>
    </div>
  );
}
