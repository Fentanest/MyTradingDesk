/** RS 벤치마크 기간봉 조회 — 지수 보드와 5분 promise 캐시를 공유한다. */

import type { DeskCandle } from "../types";
import type { DeskLiveAdapter, DeskLiveContext, DeskLiveOverlay, DeskRelativeStrengthPatch } from "./types";
import { waitForDeskRequest, withDeskRequestTimeout } from "./request-timeout";
import {
  MAJOR_INDICES,
  fetchCachedIndexSeries,
} from "@/lib/boards/indices-data";
import { IndexSeriesUnavailable } from "@/lib/boards/index-series";
import {
  foldIndexCloses,
  buildRelativeStrength,
  indexChartPointsToCloses,
  type IndexClosePoint,
  type RelativeStrengthBenchmarkId,
  type RelativeStrengthPeriod,
} from "./relative-strength";

/** Auxiliary only: consume the primary response's candles and cancel this wait, not shared index work. */
export async function fetchDeskRelativeStrength(
  ctx: DeskLiveContext,
  candles: DeskCandle[],
  resolveBenchmark: () => Promise<RelativeStrengthBenchmarkId | null>,
  unknownNote: string,
): Promise<DeskRelativeStrengthPatch> {
  ctx.signal?.throwIfAborted();
  if (!candles.length || /^\d+m$/.test(ctx.timeframe)) return { rsSeries: [], rsNote: undefined };
  const period = (["D", "W", "M", "Y"].includes(ctx.timeframe) ? ctx.timeframe : "D") as RelativeStrengthPeriod;
  const benchmark = await waitForDeskRequest(resolveBenchmark(), ctx.signal);
  if (!benchmark) return { rsSeries: [], rsNote: unknownNote };
  ctx.signal?.throwIfAborted();
  const index = await waitForDeskRequest(fetchRelativeStrengthIndex(benchmark, period), ctx.signal);
  const rsSeries = buildRelativeStrength(candles, index.points);
  return { rsSeries, rsNote: [index.note, rsSeries.length ? undefined : "공통 거래일 없음"]
    .filter(Boolean).join(" · ") || undefined };
}

export type RelativeStrengthIndexResult = {
  points: IndexClosePoint[];
  note?: string;
};

export async function fetchRelativeStrengthIndex(
  benchmarkId: RelativeStrengthBenchmarkId,
  period: RelativeStrengthPeriod,
  mode?: string,
): Promise<RelativeStrengthIndexResult> {
  const definition = MAJOR_INDICES.find((item) => item.id === benchmarkId);
  if (!definition) throw new Error("상대강도 벤치마크 정의가 없습니다");

  const readCloses = async (requestedPeriod: RelativeStrengthPeriod): Promise<RelativeStrengthIndexResult> => {
    let note: string | undefined;
    const rows = await fetchCachedIndexSeries(definition, requestedPeriod, mode).catch((error: unknown) => {
      if (!(error instanceof IndexSeriesUnavailable) || !error.latestFresh) throw error;
      note = error.message;
      return error.displayPoints;
    });
    const points = indexChartPointsToCloses(rows.filter(point => !point.forming));
    return note ? { points, note } : { points };
  };

  try {
    const exact = await readCloses(period);
    if (exact.points.length > 0 || exact.note) return exact;
    throw new Error(`${period} 지수 계열이 비어 있습니다`);
  } catch (error) {
    if (period === "D") throw error;
    const daily = await readCloses("D");
    const folded = foldIndexCloses(daily.points, period);
    if (folded.length === 0) throw error;
    return {
      points: folded,
      note: [`RS 지수 ${period} 미지원 → 일봉 달력 재집계`, daily.note].filter(Boolean).join(" · "),
    };
  }
}

/** Wait only within the primary candle request's remaining budget. */
export async function loadDeskRelativeStrength(
  fetcher: NonNullable<DeskLiveAdapter["fetchRelativeStrength"]>,
  ctx: DeskLiveContext,
  candles: DeskCandle[],
  remainingMs: number,
  isCurrent: () => boolean,
): Promise<DeskRelativeStrengthPatch | null> {
  if (!isCurrent() || ctx.signal?.aborted) return null;
  let result: DeskRelativeStrengthPatch;
  try {
    if (remainingMs <= 0) throw new Error("RS deadline");
    result = await withDeskRequestTimeout(ctx.signal,
      signal => fetcher({ ...ctx, signal }, candles), remainingMs);
  } catch {
    result = { rsSeries: [], rsNote: "지수 조회 실패" };
  }
  return isCurrent() && !ctx.signal?.aborted ? result : null;
}

export function mergeDeskRelativeStrength(prev: DeskLiveOverlay, rs: DeskRelativeStrengthPatch | null): DeskLiveOverlay {
  return rs ? { ...prev, rsSeries: rs.rsSeries, rsNote: rs.rsNote } : prev;
}
