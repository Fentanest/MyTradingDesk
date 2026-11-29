/** RS 벤치마크 기간봉 조회 — 지수 보드와 5분 promise 캐시를 공유한다. */

import type { DeskCandle } from "../types";
import type { DeskLiveAdapter, DeskLiveContext, DeskLiveOverlay, DeskRelativeStrengthPatch } from "./types";
import { waitForDeskRequest, withDeskRequestTimeout } from "./request-timeout";
import {
  MAJOR_INDICES,
  fetchCachedIndexSeries,
} from "@/lib/boards/indices-data";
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

  try {
    const exact = indexChartPointsToCloses(
      (await fetchCachedIndexSeries(definition, period, mode)).filter(point => !point.forming),
    );
    if (exact.length > 0) return { points: exact };
    throw new Error(`${period} 지수 계열이 비어 있습니다`);
  } catch (error) {
    if (period === "D") throw error;
    const daily = indexChartPointsToCloses(
      (await fetchCachedIndexSeries(definition, "D", mode)).filter(point => !point.forming),
    );
    const folded = foldIndexCloses(daily, period);
    if (folded.length === 0) throw error;
    return {
      points: folded,
      note: `RS 지수 ${period} 미지원 → 일봉 달력 재집계`,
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
