/** One mounted desk's received minute source. Estimates/socket rows never enter it. */
import type { MinuteCandlesResponse } from "@/lib/api/market";
import type { OverseasLsChartSeries } from "@/lib/api/overseas-market";
import { apiGet, apiPost } from "@/lib/api/client";
import { webSessionChain } from "@/lib/api/web-session";
import { normalizeDomesticStockCode } from "@/lib/domestic-stock-code";
import type { DeskLiveContext } from "./types";
import { waitForDeskRequest, withDeskRequestTimeout } from "./request-timeout";
import { randomUUID } from "@/lib/random-uuid";
import { parseMinuteInterval } from "@/generated/frontend-shared/strategy/strategy-timeframes";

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
  const chart = source.value.deskChart;
  const check = chart?.periodicCheck;
  return source.value.period === "3m" && chart?.period === "3m" && chart.asOf > 0 && chart.state !== "stale" && !source.value.stale &&
    !source.value.error && !source.value.liveError && !source.value.liveLegFailed && !["query_failed", "fetch_failed"].includes(source.value.emptyKind ?? "") && !source.value.truncated &&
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
    if (this.market === "us" ? ctx.timeframe !== "3m" : !/^\d+m$/.test(ctx.timeframe)) return () => {};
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

export const CHART_CACHE_SETTINGS = "/api/settings/chart-cache";
const VIEW_API = "/api/markets/chart-cache/views";
const HEARTBEAT_MS = 30_000;
export type ChartCachePolicy = {
  release_policy: "close_only" | "on_hide" | "idle_ttl";
  idle_ttl_sec: 300 | 900 | 1800 | null;
};
export const DEFAULT_CHART_CACHE_POLICY: ChartCachePolicy = { release_policy: "close_only", idle_ttl_sec: null };
export type ChartCacheSettings = ChartCachePolicy & {
  disconnect_reclaim_sec: number;
  heartbeat_interval_sec: number;
  status: { used_bytes: number; protected_bytes: number; limit_bytes: number; protected_overflow: boolean } | null;
  status_unavailable: boolean;
};

export function getChartCacheSettings(signal?: AbortSignal) {
  return withDeskRequestTimeout(signal, requestSignal =>
    apiGet<ChartCacheSettings>(CHART_CACHE_SETTINGS, { signal: requestSignal }));
}

type ChartCacheKey = { market: "kr" | "us"; symbol: string; axis: string; session: string; timeframe: string; adjusted: boolean };

export function chartCacheKey(market: "kr" | "us", code: string, exchange: string | undefined, session: string, timeframe: string): ChartCacheKey | null {
  const minute = timeframe.endsWith("m") && parseMinuteInterval(timeframe) !== null;
  if (!minute && !["D", "W", "M", "Y"].includes(timeframe)) return null;
  if (market === "kr") {
    const symbol = normalizeDomesticStockCode(code);
    if (!symbol || !["J", "NX", "UN"].includes(session)) return null;
    // The current KR Gateway composes the remaining minute intervals from 1m.
    const source = minute && !["1m", "3m", "5m", "15m", "30m", "60m"].includes(timeframe) ? "1m" : timeframe;
    return { market, symbol, axis: session, session, timeframe: source, adjusted: false };
  }
  const symbol = code.trim().toUpperCase();
  if (!exchange || !["NAS", "NYS", "AMS"].includes(exchange) || !/^[A-Z0-9.\-]{1,20}$/.test(symbol)) return null;
  return { market, symbol, axis: exchange, session: minute ? "all" : "regular", timeframe, adjusted: !minute };
}

/** The metadata lifetime is explicit and independent of received rows. */
export class DeskChartProtection {
  private viewID?: string;
  private generation = 0;
  private policy?: Promise<ChartCachePolicy>;

  open(keys: readonly ChartCacheKey[]) {
    const view_id = this.viewID ??= randomUUID();
    const session = webSessionChain();
    let policy: ChartCachePolicy | undefined;
    let generation: number | null = null;
    let closed = false, paused = false, busy = false, attached = false;
    let heartbeat: ReturnType<typeof setInterval> | undefined;
    let idle: ReturnType<typeof setTimeout> | undefined;

    const detach = (old: number) => {
      if (!session.live()) return;
      void fetch(`${VIEW_API}/detach`, {
        method: "POST", keepalive: true, credentials: "same-origin",
        headers: { "Content-Type": "application/json", "X-WTS-Request": "1" },
        body: JSON.stringify({ view_id, generation: old }),
      }).catch(() => { /* An unreachable Core reclaims the lease. */ });
    };
    const release = () => {
      clearInterval(heartbeat);
      heartbeat = undefined;
      const old = generation;
      generation = null;
      if (old !== null) detach(old);
    };
    const clearIdle = () => { clearTimeout(idle); idle = undefined; };
    const send = <T,>(action: "attach" | "renew", body: object) =>
      withDeskRequestTimeout(undefined, signal => apiPost<T>(`${VIEW_API}/${action}`, body, { signal }));

    const attach = async () => {
      if (!session.live() || closed || paused) return;
      const next = ++this.generation;
      generation = next;
      attached = false;
      busy = true;
      try {
        const result = await send<{ attached: boolean }>("attach", { view_id, generation: next, keys });
        if (generation === next) attached = result.attached === true;
        else if (result.attached) detach(next); // The old attach may have crossed its first detach.
      } catch {
        // The next heartbeat or reconnect can reattach this view.
      } finally {
        if (generation === next) busy = false;
      }
    };
    const renew = async () => {
      const current = generation;
      if (!session.live() || current === null || busy) return;
      if (!attached) { await attach(); return; }
      busy = true;
      try {
        const result = await send<{ expired: boolean }>("renew", { view_id, generation: current });
        if (generation === current && result.expired) await attach();
      } catch {
        // Retry at the next heartbeat; an expired lease is signaled by Core.
      } finally {
        if (generation === current) busy = false;
      }
    };
    const visibility = () => {
      if (closed || paused || !policy || !session.live()) return;
      const hidden = document.visibilityState === "hidden";
      if (!hidden) clearIdle();
      if (hidden && policy.release_policy === "on_hide") { release(); return; }
      if (hidden && idle !== undefined && generation === null) return;
      if (generation === null) {
        void attach();
        heartbeat = setInterval(renew, HEARTBEAT_MS);
      }
      if (hidden && policy.release_policy === "idle_ttl" && policy.idle_ttl_sec != null && idle === undefined) {
        idle = setTimeout(release, policy.idle_ttl_sec * 1000);
      }
    };
    const reconnect = () => { if (generation !== null) void attach(); };
    const hidePage = () => { paused = true; clearIdle(); release(); };
    const showPage = () => { if (paused) { paused = false; visibility(); } };
    document.addEventListener("visibilitychange", visibility);
    window.addEventListener("online", reconnect);
    window.addEventListener("pagehide", hidePage);
    window.addEventListener("pageshow", showPage);
    this.policy ??= getChartCacheSettings().catch(() => DEFAULT_CHART_CACHE_POLICY);
    void this.policy.then(value => { policy = value; visibility(); });
    return () => {
      closed = true;
      clearIdle();
      release();
      document.removeEventListener("visibilitychange", visibility);
      window.removeEventListener("online", reconnect);
      window.removeEventListener("pagehide", hidePage);
      window.removeEventListener("pageshow", showPage);
    };
  }
}
