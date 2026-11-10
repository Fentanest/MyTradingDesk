/** Bounded, user-requested chart history. No writes or background backfill. */
import { apiGet, ApiError, type ApiRequestOptions } from "./client";
import { getOverseasLsChart } from "./overseas-market";
import type { DailyLiveCandlesResponse, MinuteCandlesResponse } from "./market";
import type { DeskCandle } from "@/components/markets/shared/desk/types";
import { normalizeChartCandles, projectChartView, projectChartSeries } from "@/components/markets/shared/desk/live/chart-projection";
import { planChartRequest } from "@/components/markets/shared/desk/live/chart-request";
import { toDeskCandles, usMinuteGridExact } from "@/components/markets/shared/desk/live/us";

export const DESK_HISTORY_CALENDAR_NOTICE = "장 달력 확인 전이라 이전 기간을 표시할 수 없습니다";

function calendarUnverified(response: DailyLiveCandlesResponse | MinuteCandlesResponse | ApiError["payload"]) {
  return response?.cache_reason === "calendar_unverified" || response?.provider_error_message === "calendar_unverified";
}

export function deskHistoryRange(before: number, timeframe: string, market: "kr" | "us", tradingDate?: string) {
  return planChartRequest({ market, timeframe, before, tradingDate, limit: 2000 }).range!;
}

export type DeskHistoryRequest = {
  code: string; market: "kr" | "us"; session: string; exchange?: string; timeframe: string; before: number; beforeTradingDate?: string;
};

export type DeskHistorySeries = { candles: DeskCandle[]; officialCandles: DeskCandle[] };

/** Compatibility array view; the chart consumes both arrays below. */
export async function getDeskHistory(args: DeskHistoryRequest, options?: ApiRequestOptions): Promise<DeskCandle[]> {
  return (await getDeskHistorySeries(args, options)).candles;
}

export async function getDeskHistorySeries(args: DeskHistoryRequest, options?: ApiRequestOptions): Promise<DeskHistorySeries> {
  const plan = planChartRequest({ ...args, limit: 2000, tradingDate: args.beforeTradingDate });
  const { minute, limit } = plan;
  const range = plan.range!;
  const minutes = minute ? Number.parseInt(args.timeframe, 10) : null;
  const historyView = (rows: DeskCandle[], officialRows: DeskCandle[], observation?: Parameters<typeof projectChartView>[0]["observation"], facts: Partial<Parameters<typeof projectChartSeries>[0]> = {}) => {
    const view = projectChartSeries({...facts, rows, officialRows, minutes, observation, failureLabel: "과거 시세 조회 실패"});
    const before = (bars: DeskCandle[]) => bars.filter(row => row.time < args.before);
    return {candles: before(view.display), officialCandles: before(view.official)};
  };
  if (args.market === "us") {
    if (!args.exchange) throw new Error("거래소 미확인");
    const series = await getOverseasLsChart({ symbol: args.code, exchange: args.exchange, period: args.timeframe,
      to: range.to.replaceAll("-", ""), days: range.days, limit,
      includeToday: false, ...(minute ? { view: "desk_all_sessions_v1" as const } : {}),
    }, options);
    const rows = toDeskCandles(series.bars, null, series.deskChart, series.deskChartReason, minute);
    return historyView(rows, rows, minutes === 1 ? series.deskChart?.apiObservation : null, {error: series.error, liveError: series.liveError, liveLegOutcome: series.liveLegFailed ? "error" : undefined, emptyKind: series.emptyKind, incomplete: series.truncated, native: minutes != null && !usMinuteGridExact(minutes)});
  }
  const params = new URLSearchParams({ market: args.session, period: args.timeframe, ...(!minute ? { from: range.from } : {}), to: range.to, limit: String(limit) });
  // With no from, the gateway selects its two preceding open dates from the
  // server calendar. A fixed calendar-day page can be entirely a holiday.
  let response: DailyLiveCandlesResponse | MinuteCandlesResponse;
  try {
    response = await apiGet<DailyLiveCandlesResponse | MinuteCandlesResponse>(
      `/api/markets/realtime/${minute ? "minute" : "daily"}-candles/${encodeURIComponent(args.code)}?${params}`, options);
  } catch (error) {
    // apiGet preserves normalized error-envelope details even on HTTP 502.
    if (error instanceof ApiError && calendarUnverified(error.payload)) throw new Error(DESK_HISTORY_CALENDAR_NOTICE);
    throw error;
  }
  if (calendarUnverified(response)) {
    throw new Error(DESK_HISTORY_CALENDAR_NOTICE);
  }
  if (response.empty_kind === "history_backfill") throw new Error("과거 봉 채우는 중 — 다시 조회해 주세요");
  const input = minute && "minute_display" in response ? response.minute_display : undefined;
  const expected = ({ J: "krx", NX: "nxt", UN: "unified" } as Record<string, string>)[args.session];
  if (response.venue !== expected) throw new Error("과거 시세 조회 실패");
  const official = normalizeChartCandles(response.candles.map(bar => ({ time: bar.ts, open: bar.o, high: bar.h, low: bar.l, close: bar.c, volume: bar.v,
    ...("daily_display" in bar ? { dailyDisplay: bar.daily_display } : {}),
    ...("finality" in bar ? { finality: bar.finality, evidenceState: bar.finality } : {}),
  })));
  return historyView(input ? input.minutes.map(({candle, session, trading_date, finality}) => ({
    time:candle.ts, open:candle.open, high:candle.high, low:candle.low, close:candle.close, volume:candle.volume,
    displaySession:session, tradingDate:trading_date, attribution:"confirmed", evidenceState:finality, finality,
  })) : official, official, input, {error: response.error, liveLegOutcome: response.live_leg_outcome, emptyKind: response.empty_kind});
}
