/** L7-E2 r2: UN-unconfirmed fallback display. The supplement requests KRX/NXT
 * only while the integrated authority is unknown, shows only confirmed venue
 * verdicts, keeps the previous one until its own lifetime expires, and never
 * feeds the order path.
 */
import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { decodeSessionAuthority, type AuthorityExchange, type AuthorityResult, type ReceivedSessionAuthority } from "@/lib/api/session-authority";
import { deskOrderEventPrice } from "./order-event-price";
import { KrAuthoritySupplement, describeKrAuthoritySupplement, shouldQueryKrSupplement, type KrSupplementExchange, type KrSupplementLifetime } from "./kr-authority-supplement";

const cases = JSON.parse(readFileSync("../../contracts/fixtures/session-authority-v1/wire.json", "utf8")).cases as { id: string; response: Record<string, unknown> }[];
const authority = (id: string, exchange: AuthorityExchange, remaining = 29_000, patch: Record<string, unknown> = {}): ReceivedSessionAuthority => {
  const raw = { ...cases.find((c) => c.id === id)!.response, ...patch, exchange, server_remaining_ms: remaining };
  const decoded = decodeSessionAuthority(raw, exchange);
  assert.ok(decoded, `${id}/${exchange}`);
  return decoded;
};
const available = (value: ReceivedSessionAuthority, expiresMono = 29_000): AuthorityResult => ({ state: "available", authority: value, expiresMono });
const unavailable = (reason = "authority_response_invalid"): AuthorityResult => ({ state: "unavailable", reason });

class FakeLifetime implements KrSupplementLifetime {
  current: AuthorityResult;
  starts = 0;
  pending: Promise<AuthorityResult> | null = null;
  constructor(private readonly now: () => number, initial: AuthorityResult) { this.current = initial; }
  value(): AuthorityResult {
    const now = this.now();
    if (this.current.state === "available" && (!Number.isFinite(now) || now >= this.current.expiresMono)) {
      return unavailable("authority_expired_or_clock_anomaly");
    }
    return this.current;
  }
  async refresh(): Promise<AuthorityResult> {
    this.starts += 1;
    const next = this.pending ? await this.pending : this.value();
    this.current = next;
    return next;
  }
  reset(): void { this.current = unavailable("reset"); }
  set(next: AuthorityResult): void { this.current = next; }
}

function harness(initial: { KRX: AuthorityResult; NXT: AuthorityResult }) {
  let mono = 0;
  const updates: (string | null)[] = [];
  const fakes: Record<KrSupplementExchange, FakeLifetime> = {
    KRX: new FakeLifetime(() => mono, initial.KRX),
    NXT: new FakeLifetime(() => mono, initial.NXT),
  };
  const supplement = new KrAuthoritySupplement(
    (text) => updates.push(text),
    () => mono,
    (exchange) => fakes[exchange],
  );
  return { supplement, updates, fakes, setMono: (value: number) => { mono = value; } };
}

test("UN unknown + KRX/NXT open shows both confirmed venue phases", async () => {
  const h = harness({ KRX: unavailable("reset"), NXT: unavailable("reset") });
  assert.equal(shouldQueryKrSupplement("kr", "UN", { state: "unknown" }), true);
  h.supplement.setEnabled(true);
  h.fakes.KRX.set(available(authority("kr_krx_aftermarket", "KRX", 29_000, { active_session: "regular" })));
  h.fakes.NXT.set(available(authority("kr_nxt_pre", "NXT", 29_000, { active_session: "main" })));
  assert.equal(h.supplement.tick(), "KRX 정규장 · NXT 메인마켓");
  assert.deepEqual(h.updates.at(-1), "KRX 정규장 · NXT 메인마켓");
  await Promise.resolve();
  await Promise.resolve();
  assert.equal(h.fakes.KRX.starts, 1);
  assert.equal(h.fakes.NXT.starts, 1);
  // Repeating the same state keeps the exact same string (no flicker).
  const before = h.updates.length;
  assert.equal(h.supplement.tick(), "KRX 정규장 · NXT 메인마켓");
  assert.equal(h.updates.length, before);
});

test("only a confirmed venue is shown; unknown/unavailable individual verdicts are omitted", () => {
  const krx = available(authority("kr_krx_aftermarket", "KRX", 29_000, { active_session: "regular" }));
  const nxtUnknown = available(authority("kr_unknown", "NXT", 29_000, { reason: "calendar_unverified" }));
  assert.equal(describeKrAuthoritySupplement([
    { exchange: "KRX", result: krx },
    { exchange: "NXT", result: nxtUnknown },
  ]), "KRX 정규장");
  assert.equal(describeKrAuthoritySupplement([
    { exchange: "KRX", result: unavailable() },
    { exchange: "NXT", result: nxtUnknown },
  ]), null);
  const closed = available(authority("kr_closed", "KRX", 29_000));
  assert.equal(describeKrAuthoritySupplement([{ exchange: "KRX", result: closed }]), "KRX 휴장");
  // A trading day outside the venue window is not a calendar holiday.
  const outside = available(authority("kr_closed", "KRX", 29_000, { reason: "outside_session_window" }));
  assert.equal(describeKrAuthoritySupplement([{ exchange: "KRX", result: outside }]), "KRX 장 마감");
  const nxtOutside = available(authority("kr_closed", "NXT", 29_000, { reason: "outside_session_window" }));
  assert.equal(describeKrAuthoritySupplement([{ exchange: "NXT", result: nxtOutside }]), "NXT 장 마감");
});

test("a confirmed UN makes zero individual requests", () => {
  for (const state of ["open", "closed"] as const) {
    assert.equal(shouldQueryKrSupplement("kr", "UN", { state }), false, state);
  }
  assert.equal(shouldQueryKrSupplement("kr", "KRX", { state: "unknown" }), false);
  assert.equal(shouldQueryKrSupplement("us", "UN", { state: "unknown" }), false);
  const h = harness({ KRX: available(authority("kr_krx_aftermarket", "KRX")), NXT: unavailable() });
  h.supplement.setEnabled(false);
  assert.equal(h.supplement.tick(), null);
  assert.equal(h.fakes.KRX.starts, 0);
  assert.equal(h.fakes.NXT.starts, 0);
});

test("an expired individual verdict disappears instead of lingering", async () => {
  const h = harness({ KRX: unavailable("reset"), NXT: unavailable("reset") });
  h.supplement.setEnabled(true);
  h.fakes.KRX.set(available(authority("kr_krx_aftermarket", "KRX", 1000), 1000));
  h.fakes.NXT.set(available(authority("kr_nxt_pre", "NXT", 1000), 1000));
  assert.equal(h.supplement.tick(), "KRX 장후 시간외 · NXT 프리마켓");
  await Promise.resolve();
  await Promise.resolve();
  h.setMono(1000);
  assert.equal(h.supplement.tick(), null);
  assert.deepEqual(h.updates.at(-1), null);
});

test("a refresh in flight keeps the previous confirmed text until it resolves", async () => {
  const h = harness({ KRX: unavailable("reset"), NXT: unavailable("reset") });
  h.supplement.setEnabled(true);
  h.fakes.KRX.set(available(authority("kr_krx_aftermarket", "KRX", 29_000, { active_session: "regular" }), 29_000));
  assert.equal(h.supplement.tick(), "KRX 정규장");
  await Promise.resolve();
  await Promise.resolve();
  let resolve!: (value: AuthorityResult) => void;
  h.fakes.KRX.pending = new Promise((r) => { resolve = r; });
  h.setMono(25_000);
  h.supplement.tick();
  assert.equal(h.supplement.tick(), "KRX 정규장");
  resolve(unavailable("authority_expired"));
  await Promise.resolve();
  await Promise.resolve();
  assert.equal(h.supplement.tick(), null);
});

test("individual venue verdicts are display-only and never alter the order price path", () => {
  const unUnknown = authority("kr_unknown", "UN");
  const quote = {
    kind: "live_tick" as const, code: "005930", price: 129_000, change: 0, changeRate: 0,
    strength: null, tradeTime: "10:00:00", ts: 1000, axis: "UN" as const, tradingDate: null,
    source: "ls_sse", priceDate: "2026-09-14", quotedAt: 1_789_347_600_000, observedAt: null,
    staleReason: "", durableAt: null,
  };
  // r3: the KR price path is deliberately independent of the session authority
  // (so a temporary authority gap cannot block a sell). The supplement is even
  // more strictly display-only: no supplement value reaches the price helper.
  assert.equal(deskOrderEventPrice({
    market: "kr", requiresSessionAuthority: true, displayAuthority: unUnknown, session: "UN",
    orderAuthority: unavailable("authority_request_failed"), nowMono: 0, selectedQuote: quote, quoteStreamFresh: true,
  }), 129_000);
  const supplement = readFileSync(new URL("./kr-authority-supplement.ts", import.meta.url), "utf8");
  assert.ok(!supplement.includes("deskOrderEventPrice"));
  assert.ok(!supplement.includes("orderAuthority"));
});
