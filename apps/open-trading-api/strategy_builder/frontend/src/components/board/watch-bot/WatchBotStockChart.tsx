"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import {
  CandlestickSeries,
  HistogramSeries,
  LineSeries,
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
import { getWatchBotIndicatorSeries } from "@/lib/api/watch-bot";
import { WATCH_BOT_WORKSPACE_KIND } from "@/lib/watch-bot-profile";
import { indicatorSeriesNotice, overlayLinesFor, type OverlayLine } from "@/lib/watch-bot/indicator-lines";
import { US_CHART_HTTP_TIMEOUT_MS, withDeskRequestTimeout } from "@/components/markets/shared/desk/live/request-timeout";
import type { DeskCandle } from "@/components/markets/shared/desk/types";
import {
  WATCH_BOT_CHART_INPUTS,
  filterWatchBotChartCandles,
  normalizeWatchBotChartPeriod,
  watchBotChartTickFormatter,
  watchBotChartTimeFormatter,
  watchBotFillMarkers,
  watchBotPeriodMinutes,
  type WatchBotChartPeriod,
  type WatchBotPriceLine,
} from "@/lib/watch-bot/stock-chart";
import type { WatchBotFill, WatchBotIndicatorSeriesData } from "@/types/watch-bot";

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
  jobId,
  code,
  market,
  exchange,
  session,
  theme,
  fills,
  signalTimeframe,
  priceLines = [],
}: {
  jobId?: string;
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
  const showLinesRef = useRef(true);
  // Strategy indicator lines: own refs, so toggling never reloads candles.
  const [showIndicators, setShowIndicators] = useState(true);
  const showIndicatorsRef = useRef(true);
  const indicatorDataRef = useRef<WatchBotIndicatorSeriesData | null>(null);
  const indicatorSeriesRefs = useRef<ISeriesApi<"Line">[]>([]);
  const [indicatorLegend, setIndicatorLegend] = useState<OverlayLine[]>([]);
  const [indicatorNotice, setIndicatorNotice] = useState<string | null>(null);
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

  const clearIndicatorLines = useCallback(() => {
    for (const line of indicatorSeriesRefs.current) {
      try { chartRef.current?.removeSeries(line); } catch { /* chart already replaced */ }
    }
    indicatorSeriesRefs.current = [];
  }, []);

  /** Draws the strategy's price-axis lines on the drawn candles; removes the previous ones first. */
  const applyIndicatorLines = useCallback(() => {
    clearIndicatorLines();
    const chart = chartRef.current;
    const minute = watchBotPeriodMinutes(period) > 0;
    const drawn = new Map(shownRef.current.map(row => [row.time, (minute ? row.time : new Date(row.time * 1000).toISOString().slice(0, 10)) as Time]));
    const lines = chart && showIndicatorsRef.current ? overlayLinesFor(indicatorDataRef.current, new Set(drawn.keys())) : [];
    for (const line of lines) {
      const series = chart!.addSeries(LineSeries, {
        color: line.color, lineWidth: 1, priceLineVisible: false, lastValueVisible: false, title: line.title,
      });
      series.setData(line.points.map(point => ({ time: drawn.get(point.time)!, value: point.value })));
      indicatorSeriesRefs.current.push(series);
    }
    setIndicatorLegend(lines);
  }, [clearIndicatorLines, period]);

  const applyPriceLines = useCallback(() => {
    const series = candleRef.current;
    for (const line of priceLineRefs.current) {
      try { series?.removePriceLine(line); } catch { /* series already replaced */ }
    }
    priceLineRefs.current = [];
    if (!series || !showLinesRef.current) return;
    priceLineRefs.current = priceLinesRef.current.map(line => series.createPriceLine({
      price: line.price,
      title: line.label,
      color: line.kind === "stop" ? directionColors(theme, market).down
        : line.kind === "take" ? directionColors(theme, market).up : DESIGN_TOKENS[theme].inkFaint,
      lineWidth: 1,
      lineStyle: line.kind === "avg" ? LineStyle.Solid : LineStyle.Dashed,
      axisLabelVisible: true,
    }));
  }, [market, theme]);

  /** Filters by US session, draws bars/volume in the market zone, then markers and base lines. Returns bars shown. */
  const applyCandles = useCallback((candles: DeskCandle[]) => {
    const filtered = filterWatchBotChartCandles(candles, market, period, usSessionRef.current);
    shownRef.current = filtered.candles;
    setExcluded(filtered.excludedUnconfirmed);
    const minute = watchBotPeriodMinutes(period) > 0;
    const zone = WATCH_BOT_CHART_INPUTS[market].zone;
    chartRef.current?.applyOptions({
      localization: { timeFormatter: watchBotChartTimeFormatter(zone) },
      timeScale: { timeVisible: minute, tickMarkFormatter: watchBotChartTickFormatter(zone) },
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
    applyIndicatorLines();
    if (filtered.candles.length) chartRef.current?.timeScale().fitContent();
    return filtered.candles.length;
  }, [applyIndicatorLines, applyMarkers, applyPriceLines, market, period, theme]);

  useEffect(() => {
    showLinesRef.current = showLines;
    applyPriceLines();
  }, [showLines, applyPriceLines, lineKey]);

  useEffect(() => {
    showIndicatorsRef.current = showIndicators;
    applyIndicatorLines();
  }, [showIndicators, applyIndicatorLines]);

  // The strategy lines are read from the stored bars (never the broker); a failure is a quiet notice.
  useEffect(() => {
    if (!jobId) return;
    let active = true;
    const controller = new AbortController();
    indicatorDataRef.current = null;
    setIndicatorNotice(null);
    getWatchBotIndicatorSeries(WATCH_BOT_WORKSPACE_KIND, jobId, code, period, { signal: controller.signal })
      .then(data => {
        if (!active) return;
        indicatorDataRef.current = data;
        setIndicatorNotice(indicatorSeriesNotice(data, false));
        applyIndicatorLines();
      })
      .catch(() => {
        if (!active) return;
        indicatorDataRef.current = null;
        setIndicatorNotice(indicatorSeriesNotice(null, true));
        applyIndicatorLines();
      });
    return () => {
      active = false;
      controller.abort();
      indicatorDataRef.current = null;
      clearIndicatorLines();
    };
  }, [jobId, code, period, applyIndicatorLines, clearIndicatorLines]);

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
      indicatorSeriesRefs.current = [];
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
        {jobId ? (
          <button
            type="button"
            aria-pressed={showIndicators}
            className={`ds-btn ds-btn--sm ${showIndicators ? "ds-btn--primary" : "ds-btn--utility"}`}
            onClick={() => setShowIndicators(value => !value)}
          >
            전략 지표선 표시
          </button>
        ) : null}
        {excluded > 0 ? <span className="ds-caption">세션 미확인 {excluded}봉 제외</span> : null}
        {input.sessions.length > 0 && !(market === "us" && !minuteMode) ? <span
          aria-hidden
          style={{ width: 1, height: 24, background: "var(--ds-hairline)" }}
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
      {indicatorNotice ? <p className="ds-caption" role="status" style={{ margin: "0 0 6px" }}>{indicatorNotice}</p> : null}
      {indicatorLegend.length > 0 ? (
        <div className="ds-row ds-caption" style={{ flexWrap: "wrap", gap: 12, marginBottom: 6 }} aria-label="전략 지표선 범례">
          {indicatorLegend.map(line => (
            <span key={line.nodeId}>
              <span aria-hidden style={{ display: "inline-block", width: 14, height: 3, background: line.color, marginRight: 4, verticalAlign: "middle" }} />
              {line.title}
            </span>
          ))}
        </div>
      ) : null}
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
