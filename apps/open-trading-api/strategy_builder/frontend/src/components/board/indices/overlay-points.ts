/** U9 overlay accepts real epochs only; no sequential slots or last-write wins. */
import { normalizeTimeline } from "@/lib/boards/index-series";
export interface OverlayPoint {
  time: number; value: number; open?: number; high?: number; low?: number;
  close?: number; volume?: number | null; label?: string; forming?: boolean;
}
export function buildOverlayPoints(raw: OverlayPoint[]): OverlayPoint[] {
  return normalizeTimeline(raw, point => point.time);
}

import type { UTCTimestamp } from "lightweight-charts";
export type LineRow = {
  time: UTCTimestamp;
  value: number;
};

export type ChartRow = LineRow & {
  open: number;
  high: number;
  low: number;
  close: number;
  /** null = 거래량 미제공(막대를 그리지 않음) */
  volume: number | null;
  label: string;
  forming?: boolean;
};

function scaleValue(value: number, base: number | null, normalize: boolean) {
  return normalize && base && base !== 0 ? (value / base - 1) * 100 : value;
}

export function toLineData(points: OverlayPoint[], normalize: boolean): LineRow[] {
  const ordered = buildOverlayPoints(points);
  const base = ordered.find(point => point.value !== 0)?.value ?? null;
  return ordered.map(point => ({time: point.time as UTCTimestamp, value: scaleValue(point.value, base, normalize)}));
}

export function toChartRows(points: OverlayPoint[], normalize: boolean): ChartRow[] {
  const ordered = buildOverlayPoints(points);
  const base = ordered.find(point => point.value !== 0)?.value ?? null;
  return ordered.map(point => {
    const close = point.close ?? point.value, open = point.open ?? close;
    return { time: point.time as UTCTimestamp, value: scaleValue(close, base, normalize),
      open: scaleValue(open, base, normalize), high: scaleValue(point.high ?? Math.max(open, close), base, normalize),
      low: scaleValue(point.low ?? Math.min(open, close), base, normalize), close: scaleValue(close, base, normalize),
      volume: point.volume ?? null, label: point.label ?? "",
      ...(point.forming ? { forming: true } : {}) };
  });
}
