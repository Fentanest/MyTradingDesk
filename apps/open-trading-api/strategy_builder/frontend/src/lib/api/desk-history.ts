/** Bounded, user-requested chart history. No writes or background backfill. */
import { apiGet, type ApiRequestOptions } from "./client";
import { getOverseasLsChart } from "./overseas-market";
import { krVenueForSession } from "./session-authority";
import type { DailyLiveCandlesResponse, MinuteCandlesResponse } from "./market";
import type { DeskCandle } from "@/components/markets/shared/desk/types";
import { normalizeChartCandles, projectChartView, projectChartSeries } from "@/components/markets/shared/desk/live/chart-projection";
import { planChartRequest } from "@/components/markets/shared/desk/live/chart-request";
import { toDeskCandles } from "@/components/markets/shared/desk/live/us";
import { krAnswerIdentity, krGatewayStockCode, krInDateSpan, krResponseBoot, nextKrDisplaySeq } from "@/components/markets/shared/desk/live/kr-daily-display";
import { krNoteAfterOrigin } from "@/components/markets/shared/desk/live/kr-after-protocol";

export function deskHistoryRange(before: number, timeframe: string, market: "kr" | "us", tradingDate?: string) {
  return planChartRequest({ market, timeframe, before, tradingDate, limit: 2000 }).range!;
}

export type DeskHistoryRequest = {
  code: string; market: "kr" | "us"; session: string; exchange?: string; timeframe: string; before: number; beforeTradingDate?: string;
};

export type DeskHistorySeries = { candles: DeskCandle[]; officialCandles: DeskCandle[]; /** 받은 봉과 함께 온 실패·부분 사유. 성공으로 합치지 않고 호출자가 화면에 보인다. */ partialNote?: string };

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
    return {candles: before(view.display), officialCandles: before(view.official), ...(view.partialNote ? {partialNote: view.partialNote} : {})};
  };
  if (args.market === "us") {
    if (!args.exchange) throw new Error("거래소 미확인");
    const series = await getOverseasLsChart({ symbol: args.code, exchange: args.exchange, period: args.timeframe,
      to: range.to.replaceAll("-", ""), days: range.days, limit,
      includeToday: false, ...(minute ? { view: "desk_all_sessions_v1" as const } : {}),
    }, options);
    const rows = toDeskCandles(series.bars, null, series.deskChart, series.deskChartReason, minute, minute);
    return historyView(rows, rows, minute ? series.deskChart?.apiObservation : null, {
      error: series.error, liveError: series.liveError, liveLegOutcome: series.liveLegFailed ? "error" : undefined,
      emptyKind: series.emptyKind, incomplete: series.truncated, native: minute,
    });
  }
  const params = new URLSearchParams({ market: args.session, period: args.timeframe, ...(!minute ? { from: range.from } : {}), to: range.to, limit: String(limit) });
  // With no from, the gateway selects its two preceding open dates from the
  // server calendar. A fixed calendar-day page can be entirely a holiday.
  const displaySeq = nextKrDisplaySeq(); // after-hours display order: this request's send number
  const response = await apiGet<DailyLiveCandlesResponse | MinuteCandlesResponse>(
    `/api/markets/realtime/${minute ? "minute" : "daily"}-candles/${encodeURIComponent(args.code)}?${params}`, options);
  if (response.empty_kind === "history_backfill") throw new Error("과거 봉 채우는 중 — 다시 조회해 주세요");
  // 분봉 응답이 다른 종목을 밝히면 이 페이지의 행을 쓰지 않는다(종목 필드 생략은 허용).
  if (minute && typeof response.stock_code === "string" && response.stock_code.trim() !== ""
    && krGatewayStockCode(response.stock_code) !== krGatewayStockCode(args.code)) {
    throw new Error("과거 시세 조회 실패");
  }
  const input = minute && "minute_display" in response ? response.minute_display : undefined;
  const expected = krVenueForSession(args.session);
  if (response.venue !== expected) throw new Error("과거 시세 조회 실패");
  // AC6: a daily page naming another stock or period is not this page: none of its rows is used.
  const identity = minute ? null : krAnswerIdentity(response as DailyLiveCandlesResponse, args.code, expected, args.timeframe);
  if (identity === "other") throw new Error("과거 시세 조회 실패");
  // krx D history pages carry the after-hours display too: the same answer check (AC6) and boot
  // check as the other paths; a display outside the asked dates is not used.
  const afterPage = !minute && args.session === "J" && args.timeframe === "D";
  const proven = afterPage && identity === "proven";
  const afterBoot = proven ? krResponseBoot(response as DailyLiveCandlesResponse) : null;
  if (afterPage) krNoteAfterOrigin(afterBoot);
  const [spanFrom, spanTo] = [range.from.replaceAll("-", ""), range.to.replaceAll("-", "")];
  const official = normalizeChartCandles(response.candles.map(bar => ({ time: bar.ts, open: bar.o, high: bar.h, low: bar.l, close: bar.c, volume: bar.v,
    ...("daily_display" in bar && proven && krInDateSpan(bar.ts, spanFrom, spanTo) ? { dailyDisplay: bar.daily_display, dailyDisplaySeq: displaySeq, dailyDisplayBoot: afterBoot } : {}),
    ...("finality" in bar ? { finality: bar.finality, evidenceState: bar.finality } : {}),
  })));
  return historyView(input ? input.minutes.map(({candle, session, trading_date, finality}) => ({
    time:candle.ts, open:candle.open, high:candle.high, low:candle.low, close:candle.close, volume:candle.volume,
    displaySession:session, tradingDate:trading_date, attribution:"confirmed", evidenceState:finality, finality,
  })) : official, official, input, {error: response.error, liveLegOutcome: response.live_leg_outcome, emptyKind: response.empty_kind});
}
