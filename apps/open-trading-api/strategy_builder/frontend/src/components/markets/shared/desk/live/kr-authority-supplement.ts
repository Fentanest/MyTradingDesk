/** L7-E2 r2: when the integrated (UN) authority is server-unconfirmed, the
 * desk may show the individually confirmed KRX/NXT verdicts beside it. This is
 * display only — it never grants order permission or changes the UN state.
 *
 * One lifetime per exchange keeps the same server_remaining_ms / monotonic
 * lifetime / sequence / hash rules as the main authority. While a refresh is in
 * flight the previous confirmed verdict is retained until its own lifetime
 * expires; a disabled supplement makes no requests and clears its text.
 */
import type { AuthorityExchange, AuthorityResult, SessionAuthority } from "@/lib/api/session-authority";
import { sessionAuthorityLifetimeFor, SessionAuthorityLifetime, sessionAuthorityRefreshDue } from "@/lib/api/session-authority";
import { describeServerMarketStatus } from "@/lib/markets/domestic-market-time";

export type KrSupplementExchange = "KRX" | "NXT";
export type KrSupplementItem = { exchange: KrSupplementExchange; result: AuthorityResult };
export type KrSupplementLifetime = Pick<SessionAuthorityLifetime, "value" | "refresh" | "reset">;

const EXCHANGES: readonly KrSupplementExchange[] = ["KRX", "NXT"];
const DISABLED: AuthorityResult = { state: "unavailable", reason: "supplement_disabled" };

/** The supplement is only wanted for a KR UN tab whose own server authority is
 * `unknown`. A confirmed UN open/closed must not trigger extra venue requests. */
export function shouldQueryKrSupplement(
  market: "kr" | "us",
  exchange: AuthorityExchange | null,
  authority: Pick<SessionAuthority, "state"> | undefined,
): boolean {
  return market === "kr" && exchange === "UN" && authority?.state === "unknown";
}

/** Format only confirmed venue verdicts. Unknown/unavailable items are omitted
 * so the UN badge stays "미확인" when neither venue is confirmed. */
export function describeKrAuthoritySupplement(items: readonly KrSupplementItem[]): string | null {
  const parts: string[] = [];
  for (const exchange of EXCHANGES) {
    const item = items.find((candidate) => candidate.exchange === exchange);
    if (!item || item.result.state !== "available") continue;
    const authority = item.result.authority;
    if (authority.state === "open") parts.push(describeServerMarketStatus(authority).label);
    else if (authority.state === "closed") {
      // A venue outside its trading window is "장 마감", not a calendar holiday.
      const label = authority.reason === "calendar_closed" ? "휴장" : describeServerMarketStatus(authority).label;
      parts.push(`${exchange} ${label}`);
    }
  }
  return parts.length ? parts.join(" · ") : null;
}

function expired(result: AuthorityResult, now: number): AuthorityResult {
  if (result.state === "available" && now >= result.expiresMono) {
    return { state: "unavailable", reason: "authority_expired_or_clock_anomaly" };
  }
  return result;
}

export class KrAuthoritySupplement {
  private readonly lifetimes: Record<KrSupplementExchange, KrSupplementLifetime>;
  private readonly published: Record<KrSupplementExchange, AuthorityResult> = { KRX: DISABLED, NXT: DISABLED };
  private readonly inFlight: Record<KrSupplementExchange, boolean> = { KRX: false, NXT: false };
  private readonly lastRefresh: Record<KrSupplementExchange, number> = { KRX: -1, NXT: -1 };
  private enabled = false;
  private epoch = 0;
  private lastMono = 0;
  private text: string | null = null;

  constructor(
    private readonly onUpdate: (text: string | null) => void = () => {},
    private readonly mono: () => number = () => performance.now(),
    makeLifetime?: (exchange: KrSupplementExchange) => KrSupplementLifetime,
  ) {
    const factory = makeLifetime ?? ((exchange) => sessionAuthorityLifetimeFor("kr", mono));
    this.lifetimes = { KRX: factory("KRX"), NXT: factory("NXT") };
  }

  setEnabled(enabled: boolean): void {
    if (this.enabled === enabled) return;
    this.enabled = enabled;
    this.epoch += 1;
    this.lastMono = 0;
    for (const exchange of EXCHANGES) {
      this.lifetimes[exchange].reset();
      this.inFlight[exchange] = false;
      this.lastRefresh[exchange] = -1;
      this.published[exchange] = enabled ? { state: "unavailable", reason: "not_requested" } : DISABLED;
    }
    this.publish();
  }

  /** Advance the supplement once. Only an enabled supplement starts requests. */
  tick(): string | null {
    if (!this.enabled) return this.text;
    const now = this.mono();
    if (!Number.isFinite(now) || now < this.lastMono) {
      for (const exchange of EXCHANGES) {
        this.published[exchange] = { state: "unavailable", reason: "authority_expired_or_clock_anomaly" };
      }
      this.publish();
      return this.text;
    }
    this.lastMono = now;
    for (const exchange of EXCHANGES) {
      if (this.inFlight[exchange]) {
        this.published[exchange] = expired(this.published[exchange], now);
        continue;
      }
      const current = this.lifetimes[exchange].value();
      this.published[exchange] = current;
      if (this.lastRefresh[exchange] < 0 || sessionAuthorityRefreshDue(current, now, this.lastRefresh[exchange])) {
        this.lastRefresh[exchange] = now;
        void this.refresh(exchange);
      }
    }
    this.publish();
    return this.text;
  }

  private async refresh(exchange: KrSupplementExchange): Promise<void> {
    if (!this.enabled || this.inFlight[exchange]) return;
    const epoch = this.epoch;
    this.inFlight[exchange] = true;
    try {
      const result = await this.lifetimes[exchange].refresh(exchange);
      if (!this.enabled || epoch !== this.epoch) return;
      this.published[exchange] = result;
    } finally {
      if (epoch === this.epoch) this.inFlight[exchange] = false;
    }
    if (this.enabled && epoch === this.epoch) this.publish();
  }

  private publish(): void {
    const next = describeKrAuthoritySupplement(EXCHANGES.map((exchange) => ({ exchange, result: this.published[exchange] })));
    if (next === this.text) return;
    this.text = next;
    this.onUpdate(next);
  }
}
