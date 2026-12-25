/** N15 B1 / L7-E2 consumes the server's session identity and its
 * server-measured remaining lifetime. The browser wall clock never decides the
 * market session or the confirmation lifetime: a raw 30-second response that
 * arrives with one second left may only be trusted for that one second minus
 * the whole monotonic request RTT (#61: clock skew is not a blocker).
 *
 * Every accepted clock sample advances one high-water mark. Unchecked response
 * rereads or lowering that mark after a reversal would revive stale authority.
 * Hash fields are compared for identity only — never ordered — because a new
 * session may hash lexicographically below the previous one.
 */
import { apiGet } from "./client";
import { isSafeNonNegInt, isSha256Hex } from "@/generated/frontend-shared/utils/runtime-guards";

export type MarketCode = "kr" | "us";
export type KrExchange = "KRX" | "NXT" | "UN";
export type UsExchange = "NAS" | "NYS" | "AMS";
export type AuthorityExchange = KrExchange | UsExchange;

/** KR venue-phase vocabulary from contracts/domestic-session-contract.json. */
export type KrActiveSession =
  | "opening_auction"
  | "regular"
  | "closing_auction"
  | "post_offhours_close"
  | "post_offhours_single"
  | "krx_aftermarket"
  | "pre"
  | "main"
  | "restricted_order_entry"
  | "after"
  | "nxt_pre"
  | "krx_lead"
  | "krx_nxt_regular"
  | "closing_restriction"
  | "closing_price_after_order"
  | "closing_price_after_execution"
  | "nxt_after";
import type { UsSessionWindow } from "@/generated/frontend-shared/api/common-types";

export type UsActiveSession = UsSessionWindow;
export type ActiveSession = KrActiveSession | UsActiveSession;

/** KR desk tab ids follow the selected exchange, not a clock. */
export type KrDeskSession = "J" | "NX" | "UN";

export type SessionAuthority = {
  schema_version: 1;
  market: MarketCode;
  exchange: AuthorityExchange;
  state: "open" | "closed" | "unknown" | "unavailable";
  reason: string;
  as_of: number;
  valid_until: number;
  active_session: ActiveSession | null;
  trading_date: string | null;
  session_start_ts: number | null;
  calendar_state: "confirmed_open" | "confirmed_closed" | "rule_projected_open" | "rule_projected_closed" | "unverified" | null;
  basis: "confirmed" | "rule_projected" | "unverified" | null;
  slot_generation: string | null;
  calendar_generation: string | null;
  authority_generation: string | null;
  /** Gateway-clock remainder. Present (non-null) only on the authority route. */
  server_remaining_ms?: number | null;
  /** Display handoff for the boundary that cut `valid_until`. Never an order
   * lifetime: the client stays fail-closed until a fresh server response. */
  next_authority?: SessionAuthority;
};

/** Decoded response from /api/markets/session-authority: lifetime is required. */
export type ReceivedSessionAuthority = SessionAuthority & { server_remaining_ms: number };

const ACTIVE_BY_EXCHANGE: Record<AuthorityExchange, ReadonlySet<string>> = {
  KRX: new Set(["opening_auction", "regular", "closing_auction", "post_offhours_close", "post_offhours_single", "krx_aftermarket"]),
  NXT: new Set(["pre", "main", "restricted_order_entry", "after"]),
  UN: new Set(["nxt_pre", "opening_auction", "krx_lead", "krx_nxt_regular", "closing_restriction", "closing_price_after_order", "closing_price_after_execution", "nxt_after"]),
  NAS: new Set(["daytime", "premarket", "regular", "after"]),
  NYS: new Set(["daytime", "premarket", "regular", "after"]),
  AMS: new Set(["daytime", "premarket", "regular", "after"]),
};

export function marketForExchange(exchange: AuthorityExchange): MarketCode {
  return exchange === "KRX" || exchange === "NXT" || exchange === "UN" ? "kr" : "us";
}

export function isUsActiveSession(value: ActiveSession | null | undefined): value is UsActiveSession {
  return value === "daytime" || value === "premarket" || value === "regular" || value === "after";
}

/** Canonical KR desk session ↔ venue-axis vocabulary. */
export const KR_SESSION_TO_VENUE = {
  J: "krx",
  NX: "nxt",
  UN: "unified",
} as const;

export type KrVenue = (typeof KR_SESSION_TO_VENUE)[KrDeskSession];

const KR_VENUE_TO_SESSION: Readonly<Record<string, KrDeskSession>> = {
  krx: "J",
  nxt: "NX",
  unified: "UN",
};

const KR_EXCHANGE_TO_SESSION: Readonly<Record<string, KrDeskSession>> = {
  KRX: "J",
  NXT: "NX",
  UN: "UN",
};

export function krVenueForSession(session: string | null | undefined): KrVenue | undefined {
  return session === "J" || session === "NX" || session === "UN"
    ? KR_SESSION_TO_VENUE[session]
    : undefined;
}

export function krDeskSessionForVenue(venue: string): KrDeskSession | null {
  return Object.hasOwn(KR_VENUE_TO_SESSION, venue) ? KR_VENUE_TO_SESSION[venue] : null;
}

export function krDeskSessionForExchange(exchange: AuthorityExchange | null | undefined): KrDeskSession | null {
  return exchange !== null && exchange !== undefined && Object.hasOwn(KR_EXCHANGE_TO_SESSION, exchange)
    ? KR_EXCHANGE_TO_SESSION[exchange]
    : null;
}

export function krExchangeForSession(session: string | null | undefined): AuthorityExchange | null {
  return session === "J" ? "KRX" : session === "NX" ? "NXT" : session === "UN" ? "UN" : null;
}

export type AuthorityExpectation = AuthorityExchange | { market: MarketCode; exchange: AuthorityExchange };

function normalizeExpectation(expected: AuthorityExpectation): { market: MarketCode; exchange: AuthorityExchange } {
  return typeof expected === "string"
    ? { market: marketForExchange(expected), exchange: expected }
    : expected;
}

/** Shared wire-shape rules with api-gateway-go `validSessionAuthority`. */
function decodeAuthorityShape(
  value: unknown,
  expected: AuthorityExpectation,
  requireRemaining: boolean,
  allowNext = true,
): SessionAuthority | null {
  if (!value || typeof value !== "object" || Array.isArray(value)) return null;
  const v = value as Record<string, unknown>;
  const { market, exchange } = normalizeExpectation(expected);
  if (!(exchange in ACTIVE_BY_EXCHANGE)) return null;
  const integer = isSafeNonNegInt;
  const hash = (x: unknown) => isSha256Hex(x);
  if (v.schema_version !== 1 || v.market !== market || v.exchange !== exchange ||
      typeof v.reason !== "string" || !v.reason ||
      !integer(v.as_of) || !integer(v.valid_until) || v.valid_until <= v.as_of || v.valid_until - v.as_of > 30) return null;
  let remaining: number | null = null;
  if (requireRemaining) {
    if (!integer(v.server_remaining_ms)) return null;
    remaining = v.server_remaining_ms;
  }
  if (v.state === "unknown" || v.state === "unavailable") {
    if (["active_session", "trading_date", "session_start_ts", "calendar_generation", "authority_generation"].some(k => v[k] !== null)) return null;
    if (!(v.calendar_state === null && v.basis === null || v.state === "unknown" && v.calendar_state === "unverified" && v.basis === "unverified")) return null;
    if (v.slot_generation !== null && !(v.state === "unknown" && hash(v.slot_generation))) return null;
  } else {
    if (v.state !== "open" && v.state !== "closed") return null;
    if (!["confirmed_open", "confirmed_closed", "rule_projected_open", "rule_projected_closed"].includes(v.calendar_state as string)) return null;
    if (v.basis !== ((v.calendar_state as string).startsWith("rule_projected_") ? "rule_projected" : "confirmed")) return null;
    if (typeof v.trading_date !== "string" || !/^\d{4}-\d{2}-\d{2}$/.test(v.trading_date)) return null;
    const date = new Date(v.trading_date + "T00:00:00Z");
    if (!Number.isFinite(date.getTime()) || date.toISOString().slice(0, 10) !== v.trading_date) return null;
    if (![v.slot_generation, v.calendar_generation, v.authority_generation].every(hash)) return null;
    if (v.state === "closed") {
      if (v.active_session !== null || v.session_start_ts !== null) return null;
    } else if (!ACTIVE_BY_EXCHANGE[exchange].has(v.active_session as string) || !integer(v.session_start_ts) ||
      v.session_start_ts > v.as_of || !(v.calendar_state as string).endsWith("_open")) return null;
  }
  const decoded = { ...(v as unknown as SessionAuthority), server_remaining_ms: remaining };
  // A display handoff is allowed only one level deep and only for the same
  // market/exchange, an open|closed next section, exactly at the cut boundary,
  // and inside the same 30-second trust horizon. Any violation rejects the whole
  // response (fail-closed).
  const rawNext = v.next_authority;
  if (rawNext !== undefined && rawNext !== null) {
    if (!allowNext) return null;
    // A handoff is meaningful only on a decided parent section.
    if (v.state !== "open" && v.state !== "closed") return null;
    const next = decodeAuthorityShape(rawNext, expected, false, false);
    if (!next) return null;
    if (next.state !== "open" && next.state !== "closed") return null;
    if (next.as_of !== v.valid_until) return null;
    if (next.valid_until <= next.as_of) return null;
    if (next.valid_until > (v.as_of as number) + 30) return null;
    decoded.next_authority = Object.freeze(next);
  } else {
    delete decoded.next_authority;
  }
  return decoded;
}

/** Authority route decoder. `server_remaining_ms` is mandatory (integer >= 0). */
export function decodeSessionAuthority(value: unknown, expected: AuthorityExpectation): ReceivedSessionAuthority | null {
  return decodeAuthorityShape(value, expected, true) as ReceivedSessionAuthority | null;
}

/** The authority object embedded in a desk chart response carries no gateway
 * lifetime. It is used for identity/session display only, never for a new
 * confirmation lifetime, so it is decoded with the same shape but no remainder. */
export function decodeEmbeddedSessionAuthority(value: unknown, expected: AuthorityExpectation): SessionAuthority | null {
  return decodeAuthorityShape(value, expected, false);
}

export function fetchSessionAuthority(market: MarketCode, exchange: AuthorityExchange): Promise<unknown> {
  return apiGet(`/api/markets/session-authority?market=${encodeURIComponent(market)}&exchange=${encodeURIComponent(exchange)}`);
}

export type AuthorityHandoff = {
  readonly authority: Readonly<ReceivedSessionAuthority>;
  /** 서버가 경계에 도달했음이 단조 시계로 보장되는 시각 (`end + serverLifetime`). */
  readonly startsMono: number;
  /** 보수적 만료 시각 (`expiresMono + (next.valid_until - next.as_of) * 1000`). */
  readonly expiresMono: number;
};

export type AuthorityResult =
  | { state: "available"; authority: Readonly<ReceivedSessionAuthority>; expiresMono: number;
      handoff?: Readonly<AuthorityHandoff>; fromHandoff?: true }
  | { state: "unavailable"; reason: string };

/** Refresh a live authority before expiry so session-sensitive chart timers
 * are not repeatedly unmounted by an avoidable 30-second authority gap. */
export function sessionAuthorityRefreshDue(result: AuthorityResult, now: number, lastRefresh: number, orderResult?: AuthorityResult): boolean {
  if (!Number.isFinite(now) || !Number.isFinite(lastRefresh)) return false;
  // A promoted display handoff can only exist after the boundary passed on the
  // monotonic clock. With the order authority already expired, ask now instead
  // of waiting for the 3-second floor: the next response confirms the new
  // session and order authority together.
  if (result.state === "available" && result.fromHandoff &&
      orderResult?.state === "unavailable" && orderResult.reason === "authority_expired") return true;
  // A verified next section within five seconds of its start is not worth a
  // duplicate request that could land mid-boundary; ask right after the start.
  if (result.state === "available" && result.handoff &&
      now < result.handoff.startsMono && result.handoff.startsMono - now <= 5_000) return false;
  // A confirmation that reached its server lifetime end is an emergency: ask
  // again on this tick regardless of the 3-second floor, so a boundary-cut
  // answer does not leave a multi-second "미확인" gap. Failed/invalid responses
  // still keep the normal retry floor below.
  if (result.state === "unavailable" && result.reason === "authority_expired") return true;
  if (now - lastRefresh < 3_000) return false;
  return result.state === "unavailable" || result.expiresMono - now <= 5_000;
}

/** Display-only advancement. `orderValue` must never call this: order authority
 * stays fail-closed at `expiresMono` until a fresh server response arrives. */
export function advanceDisplayAuthority(result: AuthorityResult, now: number, clockAnomaly: boolean): AuthorityResult {
  if (result.state !== "available") return result;
  if (clockAnomaly || !Number.isFinite(now)) return { state: "unavailable", reason: "authority_expired" };
  if (now < result.expiresMono) return result;
  // RTT-wide gap after the boundary: the server may still be just before the
  // boundary, so keep the old display (no premature switch, no "미확인" blink).
  if (result.handoff && now < result.handoff.startsMono) return result;
  if (result.handoff && now < result.handoff.expiresMono) {
    return { state: "available", authority: result.handoff.authority,
      expiresMono: result.handoff.expiresMono, fromHandoff: true };
  }
  return { state: "unavailable", reason: "authority_expired" };
}

/** Server lifetime minus the whole monotonic request RTT. Neither the browser
 * wall clock nor the core's raw 30-second lifetime can reopen a stale answer. */
export function receiveSessionAuthority(raw: unknown, expected: AuthorityExpectation, start: number, end: number): AuthorityResult {
  const a = decodeSessionAuthority(raw, expected);
  if (!a) return { state: "unavailable", reason: "authority_response_invalid" };
  if (![start, end].every(Number.isFinite) || start < 0 || end < start) return { state: "unavailable", reason: "authority_clock_anomaly" };
  const serverLifetime = Math.min(a.server_remaining_ms, (a.valid_until - a.as_of) * 1000);
  const remaining = serverLifetime - (end - start);
  if (remaining <= 0) return { state: "unavailable", reason: "authority_expired" };
  const expiresMono = end + remaining;
  const result: AuthorityResult = { state: "available", authority: Object.freeze(a), expiresMono };
  const next = a.next_authority;
  if (next) {
    // The server is at the boundary no later than `end + serverLifetime`; the
    // RTT is subtracted conservatively from the next section's own lifetime.
    const startsMono = end + serverLifetime;
    const nextExpiresMono = expiresMono + (next.valid_until - next.as_of) * 1000;
    if (nextExpiresMono > startsMono) {
      result.handoff = Object.freeze({
        authority: Object.freeze({ ...next, server_remaining_ms: 0 }) as Readonly<ReceivedSessionAuthority>,
        startsMono,
        expiresMono: nextExpiresMono,
      });
    }
  }
  return result;
}

/** Compatibility name for the former display-only entry point. Display and
 * order now share the identical server-lifetime rule. */
export const receiveDisplaySessionAuthority = receiveSessionAuthority;

/** A lifetime bound to one market. Several can coexist — the L7-E lookahead for
 * a UN override day is to keep one per exchange (KRX/NXT/UN) and let the
 * display adapter choose which server phases to show. */
export function sessionAuthorityLifetimeFor(
  market: MarketCode,
  mono: () => number = () => performance.now(),
): SessionAuthorityLifetime {
  return new SessionAuthorityLifetime(mono, undefined, exchange => fetchSessionAuthority(market, exchange));
}

export class SessionAuthorityLifetime {
  private sequence = 0;
  private lastMono = 0;
  private current: AuthorityResult = { state: "unavailable", reason: "not_requested" };
  private orderCurrent: AuthorityResult = { state: "unavailable", reason: "not_requested" };
  constructor(private readonly mono: () => number = () => performance.now(),
    /** Kept for call-site compatibility; the wall clock no longer decides anything. */
    _wall: () => number = () => Date.now(),
    private readonly request: (exchange: AuthorityExchange) => Promise<unknown> = exchange => fetchSessionAuthority(marketForExchange(exchange), exchange),
    private readonly receive: typeof receiveSessionAuthority = receiveSessionAuthority) {}
  reset(): void { this.sequence++; this.current = this.orderCurrent = { state: "unavailable", reason: "reset" }; }
  private observeMono(now: number): boolean {
    if (!Number.isFinite(now) || now < this.lastMono) return false;
    this.lastMono = now;
    return true;
  }
  value(): AuthorityResult {
    const now = this.mono();
    if (!this.observeMono(now)) {
      this.current = this.orderCurrent = { state: "unavailable", reason: "authority_expired_or_clock_anomaly" };
    } else {
      // Display may cross a verified boundary with the server's pre-issued
      // next_authority. Order authority never does: it stays unavailable at
      // `expiresMono` until a fresh response arrives.
      this.current = advanceDisplayAuthority(this.current, now, false);
      if (this.orderCurrent.state === "available" && now >= this.orderCurrent.expiresMono) {
        this.orderCurrent = { state: "unavailable", reason: "authority_expired" };
      }
    }
    return Object.freeze({ ...this.current });
  }
  /** Same response and receive-time clocks as display; a rejected order result
   * cannot become available merely because the browser wall clock catches up. */
  orderValue(): AuthorityResult {
    this.value();
    return Object.freeze({ ...this.orderCurrent });
  }
  async refresh(exchange: AuthorityExchange): Promise<AuthorityResult> {
    const sequence = ++this.sequence, start = this.mono();
    if (!this.observeMono(start)) {
      this.current = this.orderCurrent = { state: "unavailable", reason: "authority_clock_anomaly" }; return this.current;
    }
    this.current = this.orderCurrent = { state: "unavailable", reason: "loading" };
    let result: AuthorityResult;
    let orderResult: AuthorityResult;
    try {
      const raw = await this.request(exchange);
      if (sequence !== this.sequence) return { state: "unavailable", reason: "superseded_response" };
      const end = this.mono();
      if (this.observeMono(end)) {
        const expected = { market: marketForExchange(exchange), exchange };
        orderResult = receiveSessionAuthority(raw, expected, start, end);
        result = this.receive(raw, expected, start, end);
      } else {
        result = orderResult = { state: "unavailable", reason: "authority_clock_anomaly" };
      }
    }
    catch { result = orderResult = { state: "unavailable", reason: "authority_request_failed" }; }
    if (sequence !== this.sequence) return { state: "unavailable", reason: "superseded_response" };
    this.current = result;
    this.orderCurrent = orderResult;
    return Object.freeze({ ...this.current });
  }
}
