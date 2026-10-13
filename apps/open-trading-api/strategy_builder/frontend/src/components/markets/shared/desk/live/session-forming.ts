/**
 * N15-R3-2 — client consumption of the server D forming envelope.
 *
 * Pure functions only. The browser does not compute ET schedules, trading
 * dates or boundaries; it maps the server object, replaces it wholesale,
 * rejects late snapshots, marks a lost connection, and expires it at the
 * server-issued lifetime measured on the local clock (skew-free).
 */
import { sessionFormingNow, type SessionForming } from "@/lib/api/session-forming";
import type { DeskCandle } from "../types";
import type { DeskSessionFormingBar } from "./types";

const normalizeSymbol = (value: string) => value.trim().toUpperCase();

/** Server envelope -> desk display object. null = F not requested (non-D). */
export function sessionFormingFromServer(
  forming: SessionForming | null,
  symbol: string,
): DeskSessionFormingBar | null {
  if (!forming) return null;
  const identity = forming.identity;
  const value = forming.bar && identity
    ? {
        time: forming.bar.time,
        open: forming.bar.open,
        high: forming.bar.high,
        low: forming.bar.low,
        close: forming.bar.close,
        volume: forming.bar.volume,
        tradingDate: identity.tradingDate ?? undefined,
        origin: forming.barKind ?? undefined,
      }
    : null;
  // Only a current value may be painted by live ticks (`unsettled`).
  const bar: DeskCandle | null = value ? Object.freeze({ ...value, unsettled: true }) : null;
  // N15-R3-3: a paused own-feed value is the last verified prefix, frozen
  // WITHOUT `unsettled` so no live tick/current styling reaches it.
  const paused =
    forming.state === "supply_paused" &&
    !!identity &&
    forming.barKind === "own_feed_aggregate" &&
    forming.supply?.state === "supply_unavailable";
  const state: DeskSessionFormingBar["state"] =
    bar && forming.state === "forming"
      ? "available"
      : forming.state === "no_trade"
        ? "no_trade"
        : paused
          ? "supply_paused"
          : forming.state === "stale"
            ? "stale"
            : "unavailable";
  const lastObservedPrefix =
    state === "supply_paused" && value && forming.reason === "last_observed_prefix"
      ? Object.freeze({ ...value })
      : null;
  return {
    schemaVersion: 1,
    displayOnly: true,
    symbol,
    tradingDate: identity?.tradingDate ?? null,
    session: forming.activeSession,
    sessionStartTs: identity?.sessionStartTs ?? null,
    windowStart: forming.windowStart,
    windowEnd: forming.windowEnd,
    authorityGeneration: identity?.authorityGeneration ?? null,
    identityKey: forming.identityKey,
    asOf: forming.asOf,
    requestGeneration: forming.requestGeneration,
    apiAuthorityBefore: forming.apiAuthorityBefore ?? null,
    nextBoundaryTs: forming.nextBoundaryTs,
    state,
    reason: forming.reason,
    kind: forming.barKind,
    priceBasis: forming.priceBasis,
    bar: state === "available" ? bar : null,
    lastObservedPrefix,
    observedOneMinuteCount: forming.observedOneMinuteCount,
    verifiedNoTradeCount: forming.verifiedNoTradeCount,
    requiredPrefixCount: forming.requiredPrefixCount,
    evidenceGeneration: forming.evidenceGeneration,
    dataAsOf: forming.dataAsOf,
    dataAsOfReason: forming.dataAsOfReason,
    observedAt: forming.observedAt,
    validUntil: forming.validUntil,
    retryAt: forming.retryAt,
    deadlineMonoMs: forming.deadlineMonoMs,
    hasServerLifetime: forming.hasServerLifetime,
    capability: forming.capability,
    connection: "ok",
    diagnostics: forming.diagnostics,
    supply: forming.supply,
  };
}

/**
 * Accept one response. The result is always either the incoming object as a
 * whole (no shallow merge keeps an old value/field) or the current one when
 * the incoming snapshot is late (older server as_of for the same symbol) or
 * belongs to another symbol/period.
 */
export function reconcileSessionForming(
  current: DeskSessionFormingBar | null | undefined,
  incoming: DeskSessionFormingBar | null | undefined,
  context: { symbol: string; timeframe: string },
  nowMono = sessionFormingNow(),
): DeskSessionFormingBar | null {
  if (context.timeframe !== "D") return null;
  const symbol = normalizeSymbol(context.symbol);
  const kept = current && normalizeSymbol(current.symbol) === symbol ? current : null;
  if (!incoming) return null;
  if (normalizeSymbol(incoming.symbol) !== symbol) return kept;
  if (kept?.requestGeneration != null && incoming.requestGeneration != null && incoming.requestGeneration < kept.requestGeneration) return revalidate(kept, nowMono);
  if (kept && kept.asOf != null && incoming.asOf != null && incoming.asOf < kept.asOf) {
    return revalidate(kept, nowMono);
  }
  // Re-validate on application: a series resolved earlier (cache, delayed
  // success, re-entry) may carry an F whose monotonic lifetime already ended.
  return revalidate(incoming, nowMono);
}

function revalidate(forming: DeskSessionFormingBar, nowMono: number): DeskSessionFormingBar {
  if (forming.hasServerLifetime && forming.deadlineMonoMs != null && nowMono >= forming.deadlineMonoMs) {
    return expireSessionForming(forming);
  }
  return forming;
}

/** The last poll failed: state unknown. No value survives, identity context does. */
export function connectionLostSessionForming(
  current: DeskSessionFormingBar | null | undefined,
): DeskSessionFormingBar | null {
  if (!current) return null;
  return {
    ...current,
    bar: null,
    lastObservedPrefix: null,
    state: "unavailable",
    reason: "connection_lost",
    dataAsOf: null,
    dataAsOfReason: "connection_lost",
    connection: "lost",
    hasServerLifetime: false,
  };
}

/** Local deadline reached: withdraw the value (the server decides the next one). */
export function expireSessionForming(current: DeskSessionFormingBar): DeskSessionFormingBar {
  return {
    ...current,
    bar: null,
    lastObservedPrefix: null,
    state: "stale",
    reason: "authority_expired",
    dataAsOf: null,
    dataAsOfReason: "authority_expired",
    hasServerLifetime: false,
  };
}

/** Monotonic ms until the value must be withdrawn; null = nothing to expire. */
export function sessionFormingExpiryDelay(
  current: DeskSessionFormingBar | null | undefined,
  nowMono = sessionFormingNow(),
): number | null {
  if (!current || !current.hasServerLifetime || current.deadlineMonoMs == null) return null;
  return Math.max(0, current.deadlineMonoMs - nowMono);
}

/**
 * N15-R3-3 — the one text/tone of the D "today" badge. `current` (the LIVE /
 * current-value accent) is only for an available value; a paused prefix,
 * no-trade, stale, lost or unavailable state is always `muted`. Wording
 * follows the plan: a supply gap reads "공급 중단" + the policy reason and
 * never claims no trade or a market closure. A provider D stays "정규 기준
 * 공급자 미확정 D" in every session (never an after-hours cumulative).
 */
export function sessionFormingBadge(forming: DeskSessionFormingBar): {
  text: string;
  tone: "current" | "muted";
} {
  if (forming.connection === "lost") return { text: "오늘 칸 · 연결 단절 · 상태 미확인", tone: "muted" };
  switch (forming.state) {
    case "available":
      return {
        text:
          forming.kind === "quote_seed"
            ? "오늘 칸 · 정규 기준 보정 시드 · 표시 전용"
            : forming.kind === "own_feed_aggregate"
              ? "오늘 칸 · API 관측 기준 세션 집계 · 표시 전용"
              : "오늘 칸 · 정규 기준 공급자 미확정 D · 표시 전용",
        tone: "current",
      };
    case "no_trade":
      return { text: "오늘 칸 · 거래 없음 또는 미제공 · 표시 전용", tone: "muted" };
    case "supply_paused": {
      const why = forming.supply?.reason ? ` · ${forming.supply.reason}` : "";
      return {
        text: forming.reason === "last_observed_prefix"
          ? `오늘 칸 · 공급 중단${why} · 마지막 관측 구간까지만(현재값 아님)`
          : `오늘 칸 · 공급 중단${why} · 관측 구간 없음`,
        tone: "muted",
      };
    }
    case "stale":
      return { text: "오늘 칸 · 서버 권위 만료 · 갱신 중", tone: "muted" };
    default: {
      // N15-R3-5: the provider-D and quote-seed outcomes are authority states.
      const provider = PROVIDER_AUTHORITY_TEXT[forming.reason];
      return { text: provider ? `오늘 칸 · ${provider}` : `오늘 칸 unavailable · ${forming.reason}`, tone: "muted" };
    }
  }
}

/** N15-R3-5 server authority reasons of the regular/after provider D. */
const PROVIDER_AUTHORITY_TEXT: Record<string, string> = {
  no_trades_or_not_provided: "거래 없음 또는 미제공",
  chart_validation_budget_exhausted: "검증 호출 예산 초과 · 이번 조회 건너뜀",
  provider_error: "공급자 D 조회 오류 · 값 없음",
  provider_no_row: "공급자 D 행 없음 · 보정 시드 없음",
  quote_seed_error: "공급자 D 행 없음 · 보정 시드 조회 오류",
  provider_captured_at_unreported: "공급자 D 취득 시각 미보고 · 값 표시 안 함",
};

const SESSION_TEXT: Record<string, string> = {
  daytime: "주간거래",
  premarket: "프리마켓",
  regular: "정규장",
  after: "애프터마켓",
};

const utc = (sec: number) => `${new Date(sec * 1000).toISOString().slice(0, 19)}Z`;

/**
 * N15-R3-5 — the one tooltip of the D today cell, built from the same server
 * object as the badge and the candle style, so a session transition replaces
 * source, notice, tooltip and authority together. Times are UTC ISO strings
 * (no browser zone). `indicatorBasisDate` is the official indicators' actual
 * last basis (the display cell is never an indicator input).
 */
export function sessionFormingTooltip(
  forming: DeskSessionFormingBar,
  indicatorBasis: { tradingDate: string | null; includesUnsettled: boolean },
): string {
  const parts: string[] = [];
  const source =
    forming.kind === "quote_seed"
      ? "정규장 보정 시드(공급자 행 아님 · provisional)"
      : forming.kind === "provider_unsettled"
        ? "정규 기준 공급자 미확정 D"
        : forming.kind === "own_feed_aggregate"
          ? "API 관측 기준 1분 prefix 집계 · 탐지 불가능한 공급 누락이 포함될 수 있음"
          : "원천 없음";
  parts.push(`원천 ${source}${forming.supply?.source ? ` · TR ${forming.supply.source}` : ""}`);
  if (forming.session) {
    const basis = forming.priceBasis === "official_regular" ? "정규장(official_regular)" : forming.priceBasis ?? "미상";
    parts.push(`표시 세션 ${SESSION_TEXT[forming.session] ?? forming.session} · 가격 기준 ${basis}`);
  }
  parts.push(`상태 ${forming.state} · 사유 ${forming.reason}`);
  if (forming.supply?.state === "supply_unavailable") {
    parts.push(`공급 정책 ${forming.supply.reason ?? "사유 미상"}(무체결·휴장 아님)`);
  }
  if (forming.kind === "provider_unsettled" || forming.kind === "quote_seed") {
    if (forming.observedAt != null) parts.push(`취득 ${utc(forming.observedAt)}(체결 시각 아님)`);
  } else if (forming.observedAt != null) {
    parts.push(`관측 ${utc(forming.observedAt)}(체결 시각 아님)`);
  }
  parts.push(
    forming.dataAsOf != null
      ? `data_as_of ${utc(forming.dataAsOf)}`
      : `data_as_of 없음(${forming.dataAsOfReason ?? "unreported"})`,
  );
  if (forming.identityKey) parts.push(`권위 ${forming.identityKey.slice(0, 12)}`);
  const basisDate = indicatorBasis.tradingDate ?? "없음";
  parts.push(
    forming.kind === "provider_unsettled" || forming.kind === "quote_seed"
      ? `공식 지표 기준일 ${basisDate}${indicatorBasis.includesUnsettled ? "(공급자 미확정 D 포함)" : ""}`
      : `공식 MA/RSI·전략·백테스트·워치봇 입력 제외 · 공식 지표 기준일 ${basisDate}`,
  );
  parts.push("표시 전용 · 저장 안 함");
  return parts.join(" · ");
}
