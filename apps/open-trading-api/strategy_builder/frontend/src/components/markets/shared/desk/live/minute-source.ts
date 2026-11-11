/** One mounted desk's received 1m source. Estimates/socket rows never enter it. */
import type { MinuteCandlesResponse } from "@/lib/api/market";
import type { OverseasLsChartSeries } from "@/lib/api/overseas-market";
import type { DeskLiveContext } from "./types";
import { waitForDeskRequest } from "./request-timeout";

const FRESH_MS = 55_000; // Reuse the current 60s poll; an older US prefix needs a connected tail check.
type Source = { market: "kr"; value: MinuteCandlesResponse } | {
  market: "us"; value: OverseasLsChartSeries;
  refresh: (signal?: AbortSignal) => Promise<OverseasLsChartSeries>;
};
const key = (ctx: DeskLiveContext) => `${ctx.code.toUpperCase()}|${ctx.exchange ?? ""}|${ctx.session}|${ctx.timeframe}`;
const stamp = (source: Source) => source.market === "kr" ? Date.parse(source.value.today_context?.as_of ?? "")
  : (source.value.deskChart?.asOf ?? 0) * 1000;
function usable(source: Source) {
  const value = source.value;
  if (value.chart_acquisition && value.chart_acquisition.state !== "finished") return false;
  if (source.market === "kr") return !source.value.error && !["query_failed", "fetch_failed"].includes(source.value.empty_kind ?? "") &&
    !!source.value.minute_display && !!source.value.today_context && /^\d{4}-\d{2}-\d{2}$/.test(source.value.today_context.trading_date);
  const check = source.value.deskChart?.periodicCheck;
  return !source.value.error && !source.value.liveError && !source.value.liveLegFailed && !["query_failed", "fetch_failed"].includes(source.value.emptyKind ?? "") && !source.value.truncated && !!source.value.deskChart?.apiObservation &&
    (!check || check.state === "applied" || check.state === "full_recompletion");
}

export class DeskMinuteSource {
  private owner: symbol | null = null;
  private scope = "";
  private source: Source | null = null;
  private at = 0;
  private pending?: Promise<unknown>;
  private onMain?: () => void;
  observeMain(listener: () => void) {
    this.onMain = listener;
    return () => { if (this.onMain === listener) this.onMain = undefined; };
  }
  followsMain(ctx: DeskLiveContext) { return this.market === "kr" && !!this.onMain && this.current(ctx) && this.source != null; }
  constructor(private market: "kr" | "us") {}
  activate(ctx: DeskLiveContext) {
    const minutes = /^([0-9]+)m$/.exec(ctx.timeframe);
    if (!minutes || (this.market === "us" && 60 % Number(minutes[1]) !== 0)) return () => {};
    const owner = Symbol();
    this.owner = owner; this.scope = key(ctx); this.source = null; this.pending = undefined;
    return () => { if (this.owner === owner) { this.owner = null; this.source = null; this.pending = undefined; } };
  }
  private current(ctx: DeskLiveContext) { return this.owner != null && this.scope === key(ctx) && !ctx.signal?.aborted; }
  offer(ctx: DeskLiveContext, source: Source) {
    if (!this.current(ctx) || source.market !== this.market) return;
    if (source.market === "kr") {
      const expected = ({J:"krx",NX:"nxt",UN:"unified"} as Record<string,string>)[ctx.session];
      if (source.value.venue !== expected) return;
      const date = source.value.today_context?.trading_date;
      if (!date || !Number.isFinite(stamp(source)) || new Date(stamp(source) + 9 * 3600_000).toISOString().slice(0,10) !== date) return;
      if (source.value.period !== "1m" && source.value.candles.some(row => new Date(row.ts * 1000 + 9 * 3600_000).toISOString().slice(0,10) === date) &&
          !source.value.minute_display?.minutes.some(row => row.trading_date === date)) return;
    }
    if (!usable(source) || !Number.isFinite(stamp(source)) ||
        (this.source && stamp(source) < stamp(this.source))) return;
    this.source = source; this.at = Math.min(performance.now(), ctx.minuteStartedAt ?? performance.now());
  }
  async trackMain<T>(ctx: DeskLiveContext, load: () => Promise<T>) {
    const before = this.source, owner = this.owner;
    const promise = load();
    if (this.current(ctx)) this.pending = promise;
    try { return await promise; } finally {
      if (this.pending === promise) this.pending = undefined;
      if (this.market === "kr" && this.owner === owner && this.current(ctx)) {
        if (this.source !== before) this.onMain?.();
        else this.source = null; // No usable new source: resume the original fallback timer.
      }
    }
  }
  async read(ctx: DeskLiveContext, market: "kr"): Promise<MinuteCandlesResponse | undefined>;
  async read(ctx: DeskLiveContext, market: "us"): Promise<OverseasLsChartSeries | undefined>;
  async read(ctx: DeskLiveContext, market: "kr" | "us") {
    if (!this.current(ctx) || market !== this.market) return;
    const lookupAt = ctx.minuteStartedAt ?? performance.now();
    if (this.pending) {
      try { await waitForDeskRequest(this.pending, ctx.signal); }
      catch (error) { if (ctx.signal?.aborted) throw error; }
    }
    if (!this.current(ctx) || !this.source) return;
    const source = this.source, owner = this.owner;
    if (source.market === "us" && ctx.usAuthority?.trading_date &&
        (source.value.deskChart?.authority.trading_date ?? source.value.bars.at(-1)?.tradingDate) !== ctx.usAuthority.trading_date) return;
    const elapsed = performance.now() - this.at;
    if (source.market === "kr" && Date.parse(`${source.value.today_context!.trading_date}T00:00:00+09:00`) + 86_400_000 <= stamp(source) + elapsed) return;
    // A main-update subscriber projects that received observation, not a newer
    // independent timer minute. Keep its original server as_of unchanged.
    if (source.market === "kr" && this.onMain) return source.value;
    const sameMinute = Math.floor((stamp(source) + Math.max(0, lookupAt - this.at)) / 60_000) === Math.floor(stamp(source) / 60_000);
    if (elapsed < FRESH_MS && sameMinute) return source.value;
    // KR's main 60s read supplies the next source (including an in-flight read
    // above). Without one, retain the existing today API instead of inventing a tail.
    if (source.market !== "us") return;
    const requestedAt = performance.now();
    const value = await source.refresh(ctx.signal);
    const next = { ...source, value };
    if (!value.deskChart?.periodicCheck || !usable(next)) throw new Error("분봉 꼬리 연결 확인 실패 · 이전 자료 유지");
    if (this.owner !== owner || !this.current(ctx)) return;
    this.offer({...ctx, minuteStartedAt:requestedAt}, next);
    return this.source?.value;
  }
}
