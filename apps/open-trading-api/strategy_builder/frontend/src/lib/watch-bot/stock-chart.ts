import type { DeskCandle } from "@/components/markets/shared/desk/types";
import type { WatchBotFill } from "@/types/watch-bot";

/** Display inputs only; these never change the job's evaluation/order scope. */
export const WATCH_BOT_CHART_INPUTS = {
  kr: { zone: "Asia/Seoul", precision: 0, sessions: [["J", "KRX"], ["NX", "NXT"], ["UN", "통합"]] },
  us: { zone: "America/New_York", precision: 4, sessions: [] },
} as const;

export function watchBotMarket(currency?: string): "kr" | "us" {
  return currency === "USD" ? "us" : "kr";
}

function periodKey(day: string, period: string) {
  if (period === "M") return day.slice(0, 7);
  if (period !== "W") return day;
  const date = new Date(`${day}T00:00:00Z`);
  date.setUTCDate(date.getUTCDate() - (date.getUTCDay() + 6) % 7);
  return date.toISOString().slice(0, 10);
}

export function watchBotFillMarkers(fills: WatchBotFill[], candles: DeskCandle[], market: "kr" | "us", period: string) {
  const input = WATCH_BOT_CHART_INPUTS[market];
  const formatter = new Intl.DateTimeFormat("en-CA", { timeZone: input.zone, year: "numeric", month: "2-digit", day: "2-digit" });
  const times = new Map(candles.map(row => {
    const day = new Date(row.time * 1000).toISOString().slice(0, 10);
    return [periodKey(day, period), day] as const;
  }));
  return fills.flatMap(fill => {
    const date = new Date(fill.timestamp);
    if (!Number.isFinite(date.getTime()) || !Number.isFinite(fill.price)) return [];
    const time = times.get(periodKey(formatter.format(date), period));
    if (!time) return [];
    const buy = fill.side.toUpperCase() === "BUY";
    return [{ time, buy, text: `${buy ? "매수" : "매도"} ${fill.price.toLocaleString("ko-KR", { maximumFractionDigits: input.precision })}` }];
  }).sort((left, right) => left.time.localeCompare(right.time));
}
