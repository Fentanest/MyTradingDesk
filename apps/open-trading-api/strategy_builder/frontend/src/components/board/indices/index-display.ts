/** 오류 원문은 거래 화면에 노출하지 않고 데이터 부재의 이유만 안내한다. */
// 서버가 고정 문구로 내는 공개 상태(마지막 확인 시각·부분값)는 그대로 보여 준다. 오류 원문이 아니다.
const FIXED_NOTICE = String.raw`(?:조회 실패 · 마지막 확인 (?:시각 미상|\S+)|연봉 [0-9·]+ 은\(는\) 받은 월봉만으로 만든 부분값입니다\(일부 월 누락\))`;
const FIXED_NOTICES = new RegExp(`^${FIXED_NOTICE}(?: · ${FIXED_NOTICE})*$`);

export function indexDataNotice(reason: string | undefined, intraday: boolean, loading = false): string {
  if (loading) return "불러오는 중";
  if (reason === "일부 과거 자료 없음") return reason;
  if (reason && FIXED_NOTICES.test(reason)) return reason;
  if (intraday && reason === "공급사 분봉 미제공 · 일봉을 선택하세요") return "분봉 자료가 없습니다. 일봉을 선택해 주세요";
  return reason && reason !== "데이터 없음" ? "조회 실패" : "데이터 없음";
}
import type { TileSnapshot } from "@/lib/boards/indices-data";
import type { IndexTimeframe } from "@/lib/boards/indices-data";
import type { IndicesRangePreset } from "./IndicesWorkbenchChart";

export const indexRangeLabels: Record<IndicesRangePreset, string> = {
  "1D": "1일", "5D": "5일", "1M": "1개월", "3M": "3개월", "6M": "6개월",
  YTD: "연초부터", "1Y": "1년", "5Y": "5년", ALL: "전체",
};

/** The intraday endpoint contains one session; a year bar cannot show one day. */
export function indexRanges(timeframe: IndexTimeframe): IndicesRangePreset[] {
  if (timeframe === "intraday") return ["ALL"];
  if (timeframe === "Y") return ["5Y", "ALL"];
  if (timeframe === "M") return ["1Y", "5Y", "ALL"];
  if (timeframe === "W") return ["3M", "6M", "YTD", "1Y", "5Y", "ALL"];
  return ["1M", "3M", "6M", "YTD", "1Y", "ALL"];
}

/** Date ranges follow actual source dates, not an assumed number of daily bars. */
export function indexRangeCount(times: readonly number[], preset: IndicesRangePreset): number {
  if (!times.length || preset === "ALL") return times.length;
  const end = new Date(times[times.length - 1] * 1000);
  const start = new Date(end);
  if (preset === "YTD") start.setUTCMonth(0, 1);
  else if (preset.endsWith("Y")) start.setUTCFullYear(start.getUTCFullYear() - Number(preset[0]));
  else if (preset.endsWith("M")) {
    // Clamp month-end instead of overflowing Feb into March.
    const day = start.getUTCDate();
    start.setUTCDate(1);
    start.setUTCMonth(start.getUTCMonth() - Number(preset[0]));
    const lastDay = new Date(Date.UTC(start.getUTCFullYear(), start.getUTCMonth() + 1, 0)).getUTCDate();
    start.setUTCDate(Math.min(day, lastDay));
  } else start.setUTCDate(start.getUTCDate() - Number(preset[0]));
  const first = times.findIndex(time => time >= start.getTime() / 1000);
  return first < 0 ? 0 : times.length - first;
}

/**
 * Logical left padding (in bars) so the first time-axis tick label ("2006. 12. 28.")
 * is centered inside the plot instead of being clipped at x=0. Keeps the same
 * right margin as the existing fitContent rightOffset.
 */
export function indexAxisLeftPaddingBars(
  rowCount: number,
  widthPx: number,
  labelPx = 96,
  rightBars = 10,
): number {
  if (!Number.isFinite(rowCount) || rowCount <= 0) return 0;
  const width = Number.isFinite(widthPx) && widthPx > 0 ? widthPx : 600;
  const halfLabel = labelPx / 2 + 6;
  const usable = Math.max(halfLabel + 1, width - halfLabel);
  const pad = ((rowCount + rightBars) * halfLabel) / Math.max(1, usable - halfLabel);
  return Math.max(1, Math.ceil(pad));
}

/** Padded logical range for the ALL preset (fitContent + left label room). */
export function indexAllLogicalRange(
  rowCount: number,
  widthPx: number,
  rightBars = 10,
): { from: number; to: number } | null {
  if (!Number.isFinite(rowCount) || rowCount <= 0) return null;
  const leftPad = indexAxisLeftPaddingBars(rowCount, widthPx, 96, rightBars);
  return { from: -leftPad - 0.5, to: rowCount - 0.5 + rightBars };
}

/** A quote-only refresh cannot erase the last chart from the same tile context. */
export function retainIndexChart(next: TileSnapshot, previous?: TileSnapshot | null): TileSnapshot {
  if (next.points.length || !previous?.points.length) return next;
  return {
    ...next, points: previous.points, spark: previous.spark,
    chartDataAsOf: previous.chartDataAsOf, chartCurrent: false,
    chartFreshness: "stale", chartError: undefined,
    chartStaleReason: next.chartError ?? next.chartStaleReason ?? "chart_unavailable",
  };
}

/** Each indicator uses the received series length; source proof is not an input. */
export function effectiveIndexIndicators<T extends { ma20: boolean; ma50: boolean; ma100: boolean; ma200: boolean }>(indicators: T, bars: number): T {
  return { ...indicators, ma20: indicators.ma20 && bars >= 20, ma50: indicators.ma50 && bars >= 50,
    ma100: indicators.ma100 && bars >= 100, ma200: indicators.ma200 && bars >= 200 };
}

export function indexMovingAverage<T>(rows: { time: T; close: number }[], period: number) {
  const result: { time: T; value: number }[] = [];
  let sum = 0;
  rows.forEach((row, index) => {
    sum += row.close;
    if (index >= period) sum -= rows[index - period].close;
    if (index >= period - 1) {
      result.push({ time: row.time, value: sum / period });
    }
  });
  return result;
}

/**
 * When selecting an overseas index that has no intraday minute bars while on the
 * intraday tab, switch automatically to the daily ("D") tab so the user sees its
 * real series instead of an empty intraday plot or stale domestic overlays.
 */
export function resolveIndexSelectionTimeframe(
  region: "domestic" | "overseas" | undefined,
  currentTimeframe: IndexTimeframe,
  hasIntradayPoints: boolean,
): IndexTimeframe {
  if (currentTimeframe === "intraday" && region === "overseas" && !hasIntradayPoints) {
    return "D";
  }
  return currentTimeframe;
}

/**
 * While the active major index has no intraday data (`intradayEmpty`), do not
 * render other markets' overlay series on the canvas.
 */
export function visibleIndexChartSeries<T>(series: readonly T[], intradayEmpty: boolean): T[] {
  return intradayEmpty ? [] : [...series];
}
