"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import {
  CandlestickSeries,
  HistogramSeries,
  createChart,
  createSeriesMarkers,
  type IChartApi,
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
import { WATCH_BOT_CHART_INPUTS, watchBotFillMarkers } from "@/lib/watch-bot/stock-chart";
import type { WatchBotFill } from "@/types/watch-bot";

type Period = "D" | "W" | "M";
const PERIODS: Array<[Period, string]> = [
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
}: {
  code: string;
  market: "kr" | "us";
  exchange?: string;
  session: string;
  theme: "light" | "dark";
  fills: WatchBotFill[];
}) {
  const containerRef = useRef<HTMLDivElement>(null);
  const chartRef = useRef<IChartApi | null>(null);
  const candleRef = useRef<ISeriesApi<"Candlestick"> | null>(null);
  const volumeRef = useRef<ISeriesApi<"Histogram"> | null>(null);
  const markersRef = useRef<ISeriesMarkersPluginApi<Time> | null>(null);
  const fillsRef = useRef(fills);
  const candlesRef = useRef<DeskCandle[]>([]);
  const input = WATCH_BOT_CHART_INPUTS[market];
  const [period, setPeriod] = useState<Period>("D");
  const [venue, setVenue] = useState(session);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const applyMarkers = useCallback(() => {
    const target = markersRef.current;
    if (!target) return;
    const colors = directionColors(theme, market);
    const markers: SeriesMarker<Time>[] = watchBotFillMarkers(fillsRef.current, candlesRef.current, market, period).map(marker => ({
      time: marker.time as Time,
      position: marker.buy ? "belowBar" : "aboveBar",
      color: marker.buy ? colors.up : colors.down,
      shape: marker.buy ? "arrowUp" : "arrowDown",
      text: marker.text,
    }));
    target.setMarkers(markers);
  }, [market, period, theme]);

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
          before: Math.floor(Date.now() / 86_400_000 + 1) * 86_400,
        }, { signal }), US_CHART_HTTP_TIMEOUT_MS);
        if (!active) return;
        candlesRef.current = candles;
        const colors = directionColors(theme, market);
        candleRef.current?.setData(candles.map(row => ({
          time: new Date(row.time * 1000).toISOString().slice(0, 10) as Time,
          open: row.open, high: row.high, low: row.low, close: row.close,
        })));
        volumeRef.current?.setData(candles.map(row => ({
          time: new Date(row.time * 1000).toISOString().slice(0, 10) as Time,
          value: row.volume, color: `${row.close >= row.open ? colors.up : colors.down}59`,
        })));
        applyMarkers();
        if (candles.length) chartRef.current?.timeScale().fitContent();
        else setError("선택한 기간·세션의 차트 데이터가 없습니다.");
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
  }, [applyMarkers, code, market, exchange, period, venue, theme]);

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
        {input.sessions.length > 0 ? <span
          aria-hidden
          style={{ width: 1, height: 24, background: "var(--ds-border)" }}
        /> : null}
        {input.sessions.map(([key, label]) => (
          <button
            key={key}
            type="button"
            className={`ds-btn ds-btn--sm ${venue === key ? "ds-btn--primary" : "ds-btn--utility"}`}
            onClick={() => setVenue(key)}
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
