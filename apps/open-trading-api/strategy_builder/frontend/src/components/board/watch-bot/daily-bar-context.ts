import type { DailyMovingAverageBarCounts } from "../../../lib/builder/movingAverageValidation";

export interface WatchBotDailyBarObservation {
  contextKey: string;
  counts: DailyMovingAverageBarCounts;
}

export function watchBotDailyBarContext(strategy: unknown, stocks: unknown, session: string, timeframe: string, params: unknown): string {
  return JSON.stringify([strategy, stocks, session, timeframe, params]);
}

export function watchBotDailyBarHint(count?: number): string {
  return count !== undefined ? `확보 ${count}봉 · 상한 ${count}` : "실행 시 확보 봉 수로 판정";
}
