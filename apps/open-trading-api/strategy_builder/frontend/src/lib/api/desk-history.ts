/** Bounded, user-requested chart history. No writes or background backfill. */
import { apiGet, ApiError, type ApiRequestOptions } from "./client";
import { getOverseasLsChart } from "./overseas-market";
import type { DailyLiveCandlesResponse, MinuteCandlesResponse } from "./market";
import type { DeskCandle } from "@/components/markets/shared/desk/types";
import { normalizeChartCandles, projectMinuteDisplay } from "@/components/markets/shared/desk/live/chart-projection";
import { toDeskCandles } from "@/components/markets/shared/desk/live/us";

export const DESK_HISTORY_CALENDAR_NOTICE = "장 달력 확인 전이라 이전 기간을 표시할 수 없습니다";

function calendarUnverified(response: DailyLiveCandlesResponse | MinuteCandlesResponse | ApiError["payload"]) {
  return response?.cache_reason === "calendar_unverified" || response?.provider_error_message === "calendar_unverified";
}

export function deskHistoryRange(before: number, timeframe: string, market: "kr" | "us", tradingDate?: string) {
  const minute = timeframe.endsWith("m");
  const date = minute && tradingDate ? tradingDate : minute ? new Intl.DateTimeFormat("en-CA", {
    timeZone: market === "us" ? "America/New_York" : "Asia/Seoul", year: "numeric", month: "2-digit", day: "2-digit",
  }).format(new Date(before * 1000)) : new Date(before * 1000).toISOString().slice(0, 10);
  const end = new Date(`${date}T00:00:00Z`);
  // Minute pages include the boundary date: the oldest row may be mid-session.
  // The API owns the trading-day window; row timestamps remove the overlap.
  if (!minute) end.setUTCDate(end.getUTCDate() - 1);
  const start = new Date(end);
  const days = minute ? 2 : timeframe === "D" ? 180 : timeframe === "W" ? 730 : 3650;
  start.setUTCDate(start.getUTCDate() - days);
  return { from: start.toISOString().slice(0, 10), to: end.toISOString().slice(0, 10), days };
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
  const minute = args.timeframe.endsWith("m");
  const range = deskHistoryRange(args.before, args.timeframe, args.market, args.beforeTradingDate);
  const minutes = minute ? Number.parseInt(args.timeframe, 10) : null;
  const before = (rows: DeskCandle[]) => rows.filter(row => row.time < args.before);
  if (args.market === "us") {
    if (!args.exchange) throw new Error("거래소 미확인");
    const series = await getOverseasLsChart({ symbol: args.code, exchange: args.exchange, period: args.timeframe,
      to: range.to.replaceAll("-", ""), days: minute ? 2 : range.days, limit: 2000,
      includeToday: false, ...(minute ? { view: "desk_all_sessions_v1" as const } : {}),
    }, options);
    if (series.error || series.liveError || series.truncated) throw new Error("과거 시세 조회 실패");
    const rows = toDeskCandles(series.bars, null, series.deskChart, series.deskChartReason, minute);
    const projected = minutes == null ? { display: rows, official: rows } : projectMinuteDisplay({
      rows, observation: minutes === 1 ? series.deskChart?.apiObservation : null, minutes, officialRows: rows,
    });
    return { candles: before(projected.display), officialCandles: before(projected.official) };
  }
  const params = new URLSearchParams({ market: args.session, period: args.timeframe, ...(!minute ? { from: range.from } : {}), to: range.to, limit: "2000" });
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
  if (response.error || (!response.candles?.length && !input?.minutes.length && ["fetch_failed", "cache_unavailable"].includes(response.empty_kind ?? ""))) throw new Error("과거 시세 조회 실패");
  const expected = ({ J: "krx", NX: "nxt", UN: "unified" } as Record<string, string>)[args.session];
  if (response.venue !== expected) throw new Error("과거 시세 조회 실패");
  const official = normalizeChartCandles(response.candles.map(bar => ({ time: bar.ts, open: bar.o, high: bar.h, low: bar.l, close: bar.c, volume: bar.v,
    ...("daily_display" in bar ? { dailyDisplay: bar.daily_display } : {}),
    ...("finality" in bar ? { finality: bar.finality, evidenceState: bar.finality } : {}),
  })));
  const projected = minutes == null ? { display: official, official } : projectMinuteDisplay({ rows: input ? input.minutes.map(({candle, session, trading_date, finality}) => ({
    time:candle.ts, open:candle.open, high:candle.high, low:candle.low, close:candle.close, volume:candle.volume,
    displaySession:session, tradingDate:trading_date, attribution:"confirmed", evidenceState:finality, finality,
  })) : official, observation: input, minutes, officialRows: official });
  return { candles: before(projected.display), officialCandles: before(projected.official) };
}
