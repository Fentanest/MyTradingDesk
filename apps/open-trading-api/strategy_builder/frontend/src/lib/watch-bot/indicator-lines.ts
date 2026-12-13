import type { WatchBotIndicatorSeriesData, WatchBotIndicatorSeriesLine } from "@/types/watch-bot";

const PALETTE = ["#f59e0b", "#3b82f6", "#a855f7", "#14b8a6", "#ec4899", "#84cc16", "#f97316", "#06b6d4"];

export function indicatorLineColor(index: number): string {
  return PALETTE[index % PALETTE.length];
}

export type OverlayLine = {
  nodeId: string;
  title: string;
  color: string;
  points: Array<{ time: number; value: number }>;
};

/**
 * Overlay lines aligned to the candles actually drawn: a point whose time is not a drawn
 * candle time is dropped (never moved), and a non-finite value is never drawn as zero.
 */
export function overlayLinesFor(
  data: WatchBotIndicatorSeriesData | null,
  candleTimes: ReadonlySet<number>,
): OverlayLine[] {
  if (!data?.available) return [];
  const lines: OverlayLine[] = [];
  const overlays: WatchBotIndicatorSeriesLine[] = data.series.filter(line => line.placement === "overlay");
  for (const line of overlays) {
    const points = line.points
      .filter(point => Number.isFinite(point.value) && candleTimes.has(point.time))
      .sort((a, b) => a.time - b.time);
    if (points.length === 0) continue;
    lines.push({ nodeId: line.node_id, title: line.title, color: indicatorLineColor(lines.length), points });
  }
  return lines;
}

/** Quiet one-line notice above the chart; `null` when the lines are simply shown. */
export function indicatorSeriesNotice(data: WatchBotIndicatorSeriesData | null, failed: boolean): string | null {
  if (failed) return "전략 지표선을 불러오지 못했습니다.";
  if (!data) return null;
  if (!data.available) return data.reason ? `전략 지표선 없음 — ${data.reason}` : "전략 지표선 없음";
  return null;
}
