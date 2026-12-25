import type { DeskCandle } from "@/components/markets/shared/desk/types";
import type { WatchBotFill } from "@/types/watch-bot";
import { zonedParts as readZonedParts } from "@/generated/frontend-shared/utils/zoned-time";
import { parseMinuteInterval } from "@/generated/frontend-shared/strategy/strategy-timeframes";

/** Display inputs only; these never change the job's evaluation/order scope. */
export const WATCH_BOT_CHART_INPUTS = {
  kr: { zone: "Asia/Seoul", precision: 0, sessions: [["J", "KRX"], ["NX", "NXT"], ["UN", "통합"]] },
  us: { zone: "America/New_York", precision: 4, sessions: [["all", "전체"], ["daytime", "주간"], ["premarket", "프리"], ["regular", "정규"], ["after", "애프터"]] },
} as const;

export const WATCH_BOT_CHART_PERIODS = ["1m", "3m", "5m", "15m", "30m", "60m", "D", "W", "M"] as const;
export type WatchBotChartPeriod = (typeof WATCH_BOT_CHART_PERIODS)[number];

export function watchBotMarket(currency?: string): "kr" | "us" {
  return currency === "USD" ? "us" : "kr";
}

/** Job signal timeframe ("5m", "1d", "1w"...) → a supported chart period; "D" when unsupported. */
export function normalizeWatchBotChartPeriod(timeframe?: string | null): WatchBotChartPeriod {
  const raw = (timeframe ?? "").trim();
  if ((WATCH_BOT_CHART_PERIODS as readonly string[]).includes(raw)) return raw as WatchBotChartPeriod;
  const lower = raw.toLowerCase();
  if (lower === "1d" || lower === "d" || lower === "day") return "D";
  if (lower === "1w" || lower === "w" || lower === "week") return "W";
  if (lower === "1mo" || lower === "month") return "M";
  if (lower === "1h") return "60m";
  const minutes = parseMinuteInterval(lower);
  if (minutes && (WATCH_BOT_CHART_PERIODS as readonly string[]).includes(`${minutes}m`)) return `${minutes}m` as WatchBotChartPeriod;
  return "D";
}

export function watchBotPeriodMinutes(period: string): number {
  return period.endsWith("m") ? Number.parseInt(period, 10) || 0 : 0;
}

/** US minute candles can be filtered by their server-attributed session; null-session bars are excluded and counted. */
export function filterWatchBotChartCandles(candles: DeskCandle[], market: "kr" | "us", period: string, session: string) {
  if (market !== "us" || watchBotPeriodMinutes(period) === 0 || session === "all") {
    return { candles, excludedUnconfirmed: 0 };
  }
  let excludedUnconfirmed = 0;
  const kept = candles.filter(row => {
    if (row.marketSession == null) { excludedUnconfirmed += 1; return false; }
    return row.marketSession === session;
  });
  return { candles: kept, excludedUnconfirmed };
}

function periodKey(day: string, period: string) {
  if (period === "M") return day.slice(0, 7);
  if (period !== "W") return day;
  const date = new Date(`${day}T00:00:00Z`);
  date.setUTCDate(date.getUTCDate() - (date.getUTCDay() + 6) % 7);
  return date.toISOString().slice(0, 10);
}

type FillMarker = { time: string | number; buy: boolean; text: string };

export function watchBotFillMarkers(fills: WatchBotFill[], candles: DeskCandle[], market: "kr" | "us", period: string): FillMarker[] {
  const input = WATCH_BOT_CHART_INPUTS[market];
  const periodMinutes = watchBotPeriodMinutes(period);
  const formatter = new Intl.DateTimeFormat("en-CA", { timeZone: input.zone, year: "numeric", month: "2-digit", day: "2-digit" });
  const times = periodMinutes > 0 ? null : new Map(candles.map(row => {
    const day = new Date(row.time * 1000).toISOString().slice(0, 10);
    return [periodKey(day, period), day] as const;
  }));
  const label = (fill: WatchBotFill) => {
    const buy = fill.side.toUpperCase() === "BUY";
    return { buy, text: `${buy ? "매수" : "매도"} ${fill.price.toLocaleString("ko-KR", { maximumFractionDigits: input.precision })}` };
  };
  if (periodMinutes > 0) {
    const span = periodMinutes * 60;
    return fills.flatMap(fill => {
      const date = new Date(fill.timestamp);
      if (!Number.isFinite(date.getTime()) || !Number.isFinite(fill.price)) return [];
      const fillSec = Math.floor(date.getTime() / 1000);
      const bar = candles.find(row => row.time <= fillSec && fillSec < row.time + span);
      return bar ? [{ time: bar.time, ...label(fill) }] : [];
    }).sort((left, right) => Number(left.time) - Number(right.time));
  }
  return fills.flatMap(fill => {
    const date = new Date(fill.timestamp);
    if (!Number.isFinite(date.getTime()) || !Number.isFinite(fill.price)) return [];
    const time = times!.get(periodKey(formatter.format(date), period));
    if (!time) return [];
    return [{ time, ...label(fill) }];
  }).sort((left, right) => String(left.time).localeCompare(String(right.time)));
}

export type WatchBotPriceLine = { price: number; label: string; kind: "avg" | "protect" | "stop" | "take" | "trail" };

/** Only finite positive prices become chart lines. */
export function validWatchBotPriceLines(lines: Array<{ price?: number | null; label: string; kind: WatchBotPriceLine["kind"] }>): WatchBotPriceLine[] {
  return lines.flatMap(line => line.price != null && Number.isFinite(line.price) && line.price > 0
    ? [{ price: line.price, label: line.label, kind: line.kind }] : []);
}

function zonedParts(seconds: number, zone: string) {
  const parts = readZonedParts(seconds * 1000, zone);
  const pad = (value: number) => String(value).padStart(2, "0");
  return {
    date: `${pad(parts.month)}/${pad(parts.day)}`,
    clock: `${pad(parts.hour)}:${pad(parts.minute)}`,
  };
}

/** Crosshair label. Minute bars (numeric time) use the market zone; daily strings pass through. */
export function watchBotChartTimeFormatter(zone: string) {
  return (time: unknown): string => {
    if (typeof time !== "number") return String(time);
    const { date, clock } = zonedParts(time, zone);
    return `${date} ${clock}`;
  };
}

/** Axis tick. TickMarkType 0..2 (year/month/day) → date; otherwise clock. Daily strings → null (library default). */
export function watchBotChartTickFormatter(zone: string) {
  return (time: unknown, tickMarkType: number): string | null => {
    if (typeof time !== "number") return null;
    const { date, clock } = zonedParts(time, zone);
    return tickMarkType <= 2 ? date : clock;
  };
}
