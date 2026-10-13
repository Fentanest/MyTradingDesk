"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import {
  CandlestickSeries,
  HistogramSeries,
  createChart,
  createSeriesMarkers,
  type BusinessDay,
  type CandlestickData,
  type HistogramData,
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
import { getDailyChart, type SessionQuoteMarket } from "@/lib/api/market";
import type { WatchBotFill } from "@/types/watch-bot";

type Period = "D" | "W" | "M";
const PERIODS: Array<[Period, string]> = [
  ["D", "일봉"],
  ["W", "주봉"],
  ["M", "월봉"],
];
const VENUES: Array<[SessionQuoteMarket, string]> = [
  ["J", "KRX"],
  ["NX", "NXT"],
  ["UN", "통합"],
];

function businessDay(value: string): BusinessDay | null {
  const normalized = value.replaceAll("-", "").slice(0, 8);
  if (normalized.length !== 8) return null;
  const year = Number(normalized.slice(0, 4));
  const month = Number(normalized.slice(4, 6));
  const day = Number(normalized.slice(6, 8));
  return year && month && day ? { year, month, day } : null;
}

function fillDay(value: string): BusinessDay | null {
  const date = new Date(value);
  return Number.isNaN(date.getTime())
    ? null
    : {
        year: date.getFullYear(),
        month: date.getMonth() + 1,
        day: date.getDate(),
      };
}

export function WatchBotStockChart({
  code,
  mode,
  fills,
}: {
  code: string;
  mode?: string;
  fills: WatchBotFill[];
}) {
  const containerRef = useRef<HTMLDivElement>(null);
  const chartRef = useRef<IChartApi | null>(null);
  const candleRef = useRef<ISeriesApi<"Candlestick"> | null>(null);
  const volumeRef = useRef<ISeriesApi<"Histogram"> | null>(null);
  const markersRef = useRef<ISeriesMarkersPluginApi<Time> | null>(null);
  const fillsRef = useRef(fills);
  const [period, setPeriod] = useState<Period>("D");
  const [venue, setVenue] = useState<SessionQuoteMarket>("J");
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const applyMarkers = useCallback(() => {
    const target = markersRef.current;
    if (!target) return;
    const liveMarkers: SeriesMarker<Time>[] = fillsRef.current
      .flatMap((fill) => {
        const day = fillDay(fill.timestamp);
        if (!day) return [];
        const buy = fill.side.toUpperCase() === "BUY";
        return [
          {
            time: day as Time,
            position: buy ? ("belowBar" as const) : ("aboveBar" as const),
            color: buy
              ? directionColors("light", "kr").up
              : directionColors("light", "kr").down,
            shape: buy ? ("arrowUp" as const) : ("arrowDown" as const),
            text: `${buy ? "매수" : "매도"} ${Math.round(fill.price).toLocaleString("ko-KR")}`,
          },
        ];
      });
    const markers = liveMarkers
      .sort((left, right) => {
        const a = left.time as BusinessDay;
        const b = right.time as BusinessDay;
        return (
          a.year * 10_000 +
          a.month * 100 +
          a.day -
          (b.year * 10_000 + b.month * 100 + b.day)
        );
      });
    target.setMarkers(markers);
  }, []);

  useEffect(() => {
    fillsRef.current = fills;
    applyMarkers();
  }, [applyMarkers, fills]);

  useEffect(() => {
    const element = containerRef.current;
    if (!element) return;
    const chart = createChart(element, {
      autoSize: true,
      ...chartThemeOptions("light"),
      trackingMode: { exitMode: 1 },
      handleScroll: { horzTouchDrag: true, vertTouchDrag: false },
      handleScale: { pinch: true },
    });
    chartRef.current = chart;
    candleRef.current = chart.addSeries(
      CandlestickSeries,
      candleSeriesOptions("light", "kr"),
    );
    volumeRef.current = chart.addSeries(
      HistogramSeries,
      {
        color: DESIGN_TOKENS.light.inkFaint,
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
  }, []);


  useEffect(() => {
    let active = true;
    const load = async () => {
      setLoading(true);
      setError(null);
      try {
        const response = await getDailyChart(
          code,
          mode,
          undefined,
          undefined,
          period,
          venue,
        );
        if (!active) return;
        const candleByDay = new Map<string, CandlestickData<Time>>();
        const volumeByDay = new Map<string, HistogramData<Time>>();
        for (const row of Array.isArray(response.output2)
          ? response.output2
          : []) {
          const day = businessDay(row.stck_bsop_date ?? "");
          if (!day) continue;
          const open = Number(row.stck_oprc);
          const high = Number(row.stck_hgpr);
          const low = Number(row.stck_lwpr);
          const close = Number(row.stck_clpr);
          if (![open, high, low, close].every(Number.isFinite) || close <= 0)
            continue;
          const key = row.stck_bsop_date as string;
          candleByDay.set(key, { time: day as Time, open, high, low, close });
          volumeByDay.set(key, {
            time: day as Time,
            value: Number(row.acml_vol) || 0,
            color:
              close >= open ? "rgba(239,68,68,.35)" : "rgba(59,130,246,.35)",
          });
        }
        const keys = [...candleByDay.keys()].sort();
        candleRef.current?.setData(keys.map((key) => candleByDay.get(key)!));
        volumeRef.current?.setData(keys.map((key) => volumeByDay.get(key)!));
        applyMarkers();
        if (keys.length) chartRef.current?.timeScale().fitContent();
        else setError("선택한 기간·세션의 차트 데이터가 없습니다.");
      } catch (reason) {
        if (active)
          setError(reason instanceof Error ? reason.message : "차트 조회 실패");
      } finally {
        if (active) setLoading(false);
      }
    };
    void load();
    return () => {
      active = false;
    };
  }, [applyMarkers, code, mode, period, venue]);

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
        <span
          aria-hidden
          style={{ width: 1, height: 24, background: "var(--ds-border)" }}
        />
        {VENUES.map(([key, label]) => (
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
          <Loader2 className="ds-icon ds-icon--sm" aria-label="차트 조회 중" />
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
      <p className="ds-caption">
        겹치는 KRX/NXT 시간대는 체결 시각만으로 거래소를 구분할 수 없어 선택한
        세션 창으로 자르며, 원천 가격은 통합 체결 기준일 수 있습니다.
      </p>
    </div>
  );
}
