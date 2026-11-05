/** Request policy inputs only. Provider wire formats remain in their adapters. */
const CHART_REQUEST_INPUTS = {
  kr: { zone: "Asia/Seoul", firstLimits: { "60m": 12 } as Record<string, number> },
  us: { zone: "America/New_York", firstLimits: {} as Record<string, number> },
};

export function planChartRequest(args: {
  market: "kr" | "us"; timeframe: string; limit: number;
  before?: number; tradingDate?: string;
}) {
  const input = CHART_REQUEST_INPUTS[args.market];
  const minute = args.timeframe.endsWith("m");
  if (args.before == null) return {
    minute, limit: input.firstLimits[args.timeframe] ?? args.limit, range: undefined,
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
