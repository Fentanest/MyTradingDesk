/** 오류 원문은 거래 화면에 노출하지 않고 데이터 부재의 이유만 안내한다. */
export function indexDataNotice(reason: string | undefined, intraday: boolean): string {
  void intraday;
  return reason ? "조회 실패" : "데이터 없음";
}
import type { TileSnapshot } from "@/lib/boards/indices-data";

/** A quote-only refresh cannot erase the last chart from the same tile context. */
export function retainIndexChart(next: TileSnapshot, previous?: TileSnapshot | null): TileSnapshot {
  if (next.points.length || !previous?.points.length) return next;
  return {
    ...next, points: previous.points, spark: previous.spark,
    chartDataAsOf: previous.chartDataAsOf, chartIntradayVerified: false,
    chartFreshness: "stale", chartError: undefined,
    chartStaleReason: next.chartError ?? next.chartStaleReason ?? "chart_unavailable",
  };
}
