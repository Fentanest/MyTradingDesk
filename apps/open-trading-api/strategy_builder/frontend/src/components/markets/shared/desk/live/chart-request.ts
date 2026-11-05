/** Request policy inputs only. Provider wire formats remain in their adapters. */
// A canonical 1440px window keeps ordinary desktop/mobile requests identical.
// Wider screens use the same rule. This is a data budget, not a device branch.
export const CHART_CANONICAL_WIDTH = 1440;
export const CHART_BAR_WIDTH = 6;
export const CHART_INDICATOR_LOOKBACK = 120;

export function planFirstChartWindow(args: {
  timeframe: string; width?: number; lookback?: number; sourceMinutes?: number;
}) {
  const width = Number.isFinite(args.width) ? Math.max(CHART_CANONICAL_WIDTH, args.width!) : CHART_CANONICAL_WIDTH;
  const visibleBars = Math.ceil(width / CHART_BAR_WIDTH);
  const minutes = Number.parseInt(args.timeframe, 10);
  // RSI(14) is recursive: 120 bars alone cannot reproduce its seed. Minute
  // indicators reset at time gaps. Both markets have a break within 24 hours,
  // so retaining a whole day's bars before the visible window includes the
  // entire contiguous segment (and its exact RSI seed), not an approximation.
  const warmupBars = Math.max((args.lookback ?? CHART_INDICATOR_LOOKBACK) - 1,
    Math.ceil(24 * 60 / minutes));
  // The US exact-grid adapter requests 1m source rows for N-minute display.
  const sourceMinutes = args.sourceMinutes ?? minutes;
  return { visibleBars, warmupBars, limit: (visibleBars + warmupBars) * minutes / sourceMinutes };
}
const CHART_REQUEST_INPUTS = {
  kr: { zone: "Asia/Seoul", minuteSource: "native" },
  us: { zone: "America/New_York", minuteSource: "exact-grid-1m" },
};

export function planChartRequest(args: {
  market: "kr" | "us"; timeframe: string; limit: number;
  before?: number; tradingDate?: string; width?: number; lookback?: number;
}) {
  const input = CHART_REQUEST_INPUTS[args.market];
  const minute = args.timeframe.endsWith("m");
  const minutes = Number.parseInt(args.timeframe, 10);
  const sourceMinutes = input.minuteSource === "exact-grid-1m" && 60 % minutes === 0 ? 1 : minutes;
  if (args.before == null) return {
    minute, limit: minute ? Math.min(args.limit, planFirstChartWindow({ ...args, sourceMinutes }).limit) : args.limit, range: undefined,
  };
  const date = minute && args.tradingDate ? args.tradingDate : minute
    ? new Intl.DateTimeFormat("en-CA", {
        timeZone: input.zone, year: "numeric", month: "2-digit", day: "2-digit",
      }).format(new Date(args.before * 1000))
    : new Date(args.before * 1000).toISOString().slice(0, 10);
  const end = new Date(`${date}T00:00:00Z`);
  // Include the boundary session for minute pages; consumers remove row overlap.
  if (!minute) end.setUTCDate(end.getUTCDate() - 1);
  const start = new Date(end);
  const days = minute ? 2 : args.timeframe === "D" ? 180 : args.timeframe === "W" ? 730 : 3650;
  start.setUTCDate(start.getUTCDate() - days);
  return { minute, limit: args.limit, range: {
    from: start.toISOString().slice(0, 10), to: end.toISOString().slice(0, 10), days,
  } };
}
