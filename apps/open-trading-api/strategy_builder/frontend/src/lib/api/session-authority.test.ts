/** B1/L7-E2 synthetic server and monotonic inputs; no desk controller or
 * provider call. The browser wall clock no longer decides session identity or
 * confirmation lifetime — only the server remainder and a monotonic clock do.
 */
import "@/test-support/network-isolation";
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import {
  decodeSessionAuthority,
  decodeEmbeddedSessionAuthority,
  fetchSessionAuthority,
  receiveDisplaySessionAuthority,
  receiveSessionAuthority,
  SessionAuthorityLifetime,
  sessionAuthorityLifetimeFor,
  sessionAuthorityRefreshDue,
  type AuthorityExchange,
  type AuthorityResult,
} from "./session-authority";

const fixtures = JSON.parse(readFileSync("../../contracts/fixtures/session-authority-v1/wire.json", "utf8")).cases as { id: string; response: Record<string, unknown> }[];
const byId = (id: string) => fixtures.find((fixture) => fixture.id === id)!.response;
const withRemaining = (response: Record<string, unknown>, remaining = 29_000): Record<string, unknown> => ({ ...response, server_remaining_ms: remaining });
const base = withRemaining(byId("open"));
const EXCHANGE_BY_ID: Record<string, AuthorityExchange> = {
  open: "NAS", closed: "NAS", unknown: "NAS", unavailable: "NAS", projected: "NAS",
  kr_un_regular: "UN", kr_un_nxt_pre: "UN", kr_un_closing_price_after_execution: "UN", kr_un_nxt_after: "UN",
  kr_nxt_pre: "NXT", kr_krx_aftermarket: "KRX", kr_closed: "UN", kr_unknown: "UN",
};

test("wire fixtures decode with the gateway shape for KR and US", () => {
  assert.equal(fixtures.length, 13);
  for (const c of fixtures) {
    const decoded = decodeSessionAuthority(withRemaining(c.response), EXCHANGE_BY_ID[c.id]);
    assert.ok(decoded, c.id);
    assert.equal(decoded.market, c.id.startsWith("kr_") ? "kr" : "us");
  }
  // The embedded chart authority has the same shape but no gateway lifetime.
  assert.ok(decodeEmbeddedSessionAuthority(byId("open"), "NAS"));
  assert.equal(decodeEmbeddedSessionAuthority(byId("open"), "NAS")!.server_remaining_ms, null);
});

test("server_remaining_ms is mandatory and signed integers stay integer/positive", () => {
  assert.equal(decodeSessionAuthority(byId("open"), "NAS"), null);
  for (const remaining of [-1, 1.5, "29000", null, undefined]) {
    assert.equal(decodeSessionAuthority({ ...base, server_remaining_ms: remaining }, "NAS"), null, String(remaining));
  }
  assert.equal(decodeSessionAuthority({ ...base, server_remaining_ms: 0 }, "NAS")!.server_remaining_ms, 0);
});

test("shared nullable states and strict field combinations", () => {
  for (const [key, value] of Object.entries({
    schema_version: 2, market: "kr", exchange: "NYS", state: "future", reason: "", as_of: null,
    valid_until: base.as_of, active_session: null, session_start_ts: null, trading_date: "2026-02-30",
    calendar_state: "confirmed_closed", basis: "rule_projected", slot_generation: "",
    calendar_generation: null, authority_generation: null,
  })) assert.equal(decodeSessionAuthority({ ...base, [key]: value }, "NAS"), null, key);
  for (const key of Object.keys(base)) {
    const v = { ...base };
    delete v[key];
    assert.equal(decodeSessionAuthority(v, "NAS"), null, key);
  }
  assert.equal(decodeSessionAuthority({ ...base, as_of: Number.MAX_SAFE_INTEGER + 1 }, "NAS"), null);
});

test("active_session vocabulary is scoped per market and exchange", () => {
  // KRX only knows KRX phases; NXT only NXT phases; UN only integrated desk
  // phases; US only ET window names. A venue-open claim from another axis is invalid.
  const cases = [
    ["kr_krx_aftermarket", "KRX", "pre"],
    ["kr_nxt_pre", "NXT", "regular"],
    ["kr_un_regular", "UN", "main"],
    ["open", "NAS", "krx_nxt_regular"],
    ["kr_un_nxt_pre", "UN", "premarket"],
    ["kr_nxt_pre", "NXT", "opening_auction"],
  ] as const;
  for (const [id, exchange, active] of cases) {
    assert.equal(decodeSessionAuthority({ ...withRemaining(byId(id)), active_session: active }, exchange), null, `${exchange}:${active}`);
  }
  assert.equal(decodeSessionAuthority({ ...withRemaining(byId("kr_nxt_pre")), exchange: "KRX" }, "KRX"), null);
});

test("repaired closed authority is accepted without a session", () => {
  const closed = withRemaining(byId("closed"));
  const repaired = { ...closed, active_session: null, session_start_ts: null };
  const decoded = decodeSessionAuthority(repaired, "NAS");
  assert.ok(decoded);
  assert.equal(decoded.state, "closed");
  assert.equal(decoded.active_session, null);
  assert.equal(decoded.session_start_ts, null);
  assert.equal(decodeSessionAuthority({ ...repaired, active_session: "premarket" }, "NAS"), null);
  assert.equal(decodeSessionAuthority({ ...repaired, session_start_ts: closed.as_of }, "NAS"), null);
});

test("raw 30-second answer with one second left cannot regain its original life (#61 1)", () => {
  const raw = withRemaining(byId("open"), 1000);
  const result = receiveSessionAuthority(raw, "NAS", 0, 250);
  assert.equal(result.state, "available");
  if (result.state === "available") {
    assert.equal(result.expiresMono, 1000);
    assert.ok(result.expiresMono - 250 <= 1000 - 250);
    assert.notEqual(result.expiresMono, 30_000);
  }
  // The whole RTT that crosses the remainder rejects instead of becoming available.
  assert.equal(receiveSessionAuthority(raw, "NAS", 0, 1000).state, "unavailable");
  assert.equal(receiveSessionAuthority(raw, "NAS", 0, 1001).state, "unavailable");
});

test("same-session recheck and a lexicographically smaller next hash both pass (#61 2)", () => {
  const same = receiveSessionAuthority(base, "NAS", 0, 10);
  const recheck = receiveSessionAuthority(base, "NAS", 10, 20);
  assert.equal(same.state, "available");
  assert.equal(recheck.state, "available");
  if (same.state === "available" && recheck.state === "available") {
    assert.equal(same.authority.authority_generation, recheck.authority.authority_generation);
  }
  const next = { ...base, authority_generation: "0".repeat(64) };
  const nextResult = receiveSessionAuthority(next, "NAS", 20, 30);
  assert.equal(nextResult.state, "available");
  if (nextResult.state === "available") assert.equal(nextResult.authority.authority_generation, "0".repeat(64));
});

test("a discarded earlier sequence cannot land after a newer response", async () => {
  let mono = 100;
  const pending: ((value: unknown) => void)[] = [];
  const lifetime = new SessionAuthorityLifetime(() => mono, undefined, () => new Promise((resolve) => pending.push(resolve)));
  const first = lifetime.refresh("NAS");
  const second = lifetime.refresh("NAS");
  mono = 110;
  pending[1](base);
  assert.equal((await second).state, "available");
  pending[0]({ ...base, authority_generation: "d".repeat(64) });
  const stale = await first;
  assert.equal(stale.state, "unavailable");
  if (stale.state === "unavailable") assert.equal(stale.reason, "superseded_response");
  const stable = lifetime.value();
  assert.equal(stable.state, "available");
  if (stable.state === "available") assert.equal(stable.authority.authority_generation, base.authority_generation);
});

test("100ms remainder blocks once the monotonic send instant passes (#61 3)", async () => {
  let mono = 0;
  const raw = withRemaining(byId("open"), 100);
  const lifetime = new SessionAuthorityLifetime(() => mono, undefined, async () => raw);
  await lifetime.refresh("NAS");
  assert.equal(lifetime.orderValue().state, "available");
  mono = 100;
  assert.equal(lifetime.orderValue().state, "unavailable");
  const strict = receiveSessionAuthority(raw, "NAS", 0, 0);
  assert.equal(strict.state, "available");
  if (strict.state === "available") assert.equal(strict.expiresMono, 100);
});

test("reset and monotonic reversal cannot revive authority", async () => {
  let mono = 100;
  let resolve!: (value: unknown) => void;
  const clock = new SessionAuthorityLifetime(() => mono, () => (base.as_of as number) * 1000 + 1000, () => new Promise((r) => { resolve = r; }));
  const first = clock.refresh("NAS");
  clock.reset();
  mono = 200;
  resolve(base);
  assert.equal((await first).state, "unavailable");
  assert.equal(clock.value().state, "unavailable");
  const second = clock.refresh("NAS");
  mono = 300;
  resolve(base);
  assert.equal((await second).state, "available");
  mono = 30_200;
  assert.equal(clock.value().state, "unavailable");
  mono = -1;
  assert.equal(clock.value().state, "unavailable");
});

test("late request order, mutation and unchecked reads", async () => {
  let mono = 0;
  const pending: ((value: unknown) => void)[] = [];
  const c = new SessionAuthorityLifetime(() => mono, undefined, () => new Promise((r) => pending.push(r)));
  const first = c.refresh("NAS"), second = c.refresh("NAS");
  mono = 1;
  pending[1](base);
  const current = await second;
  assert.equal(current.state, "available");
  if (current.state === "available") {
    assert.ok(Object.isFrozen(current.authority));
    assert.ok(Object.isFrozen(current));
  }
  pending[0]({ ...base, authority_generation: "d".repeat(64) });
  await first;
  const stable = c.value();
  if (stable.state === "available") assert.equal(stable.authority.authority_generation, base.authority_generation);
  mono = -1;
  assert.equal(c.value().state, "unavailable");
  for (const invalidRead of [undefined, 900, NaN]) {
    let now = 100;
    let resolve!: (value: unknown) => void;
    let calls = 0;
    const clock = new SessionAuthorityLifetime(() => now, () => (base.as_of as number) * 1000 + 1000, () => { calls += 1; return new Promise((r) => { resolve = r; }); });
    const request = clock.refresh("NAS");
    now = 1000;
    assert.equal(clock.value().state, "unavailable");
    if (invalidRead !== undefined) {
      now = invalidRead;
      assert.equal(clock.value().state, "unavailable");
    }
    now = 950;
    resolve(base);
    assert.equal((await request).state, "unavailable");
    now = 975;
    assert.equal((await clock.refresh("NAS")).state, "unavailable");
    assert.equal(calls, 1);
  }
  let reads = 0;
  const samples = [100, 200];
  const once = new SessionAuthorityLifetime(() => { assert.ok(reads < samples.length); return samples[reads++]; }, () => (base.as_of as number) * 1000 + 1000, async () => base);
  assert.equal((await once.refresh("NAS")).state, "available");
  assert.equal(reads, 2);
});

test("the canonical route carries market and exchange for each market", async () => {
  const original = globalThis.fetch;
  const urls: string[] = [];
  globalThis.fetch = async (input) => {
    const url = String(input);
    urls.push(url);
    const body = url.includes("market=kr") ? withRemaining(byId("kr_un_regular")) : base;
    return new Response(JSON.stringify(body), { status: 200, headers: { "content-type": "application/json" } });
  };
  try {
    const us = new SessionAuthorityLifetime(() => 100, () => (base.as_of as number) * 1000 + 1000);
    assert.equal((await us.refresh("NAS")).state, "available");
    assert.match(urls.at(-1)!, /\/api\/markets\/session-authority\?market=us&exchange=NAS$/);
    assert.equal((await sessionAuthorityLifetimeFor("kr").refresh("UN")).state, "available");
    assert.match(urls.at(-1)!, /\/api\/markets\/session-authority\?market=kr&exchange=UN$/);
    await fetchSessionAuthority("kr", "KRX");
    assert.match(urls.at(-1)!, /market=kr&exchange=KRX$/);
    globalThis.fetch = async () => { throw new Error("offline"); };
    assert.equal((await us.refresh("NAS")).state, "unavailable");
  } finally { globalThis.fetch = original; }
});

test("UC-4 authority refresh starts before expiry and keeps the 3-minute chart clock mounted", () => {
  const available = { state: "available" as const, authority: base as unknown as NonNullable<ReturnType<typeof decodeSessionAuthority>>, expiresMono: 30_000 };
  assert.equal(sessionAuthorityRefreshDue(available, 24_000, 0), false);
  assert.equal(sessionAuthorityRefreshDue(available, 25_000, 0), true);
  assert.equal(sessionAuthorityRefreshDue(available, 26_000, 24_000), false);
  assert.equal(sessionAuthorityRefreshDue({ state: "unavailable", reason: "expired" }, 31_000, 25_000), true);
});

test("expired authority bypasses the 3-second retry floor; failures keep it", () => {
  assert.equal(sessionAuthorityRefreshDue({ state: "unavailable", reason: "authority_expired" }, 1_000, 900), true);
  assert.equal(sessionAuthorityRefreshDue({ state: "unavailable", reason: "authority_request_failed" }, 1_000, 900), false);
  assert.equal(sessionAuthorityRefreshDue({ state: "unavailable", reason: "authority_response_invalid" }, 1_000, 900), false);
  assert.equal(sessionAuthorityRefreshDue({ state: "unavailable", reason: "authority_clock_anomaly" }, 1_000, 900), false);
});

test("a boundary-cut authority resumes within one RTT (plus one tick), not two seconds", () => {
  const open = byId("open");
  const before = receiveSessionAuthority(
    { ...open, as_of: 0, valid_until: 1, session_start_ts: 0, server_remaining_ms: 1000 }, "NAS", 0, 0,
  );
  assert.equal(before.state, "available");
  const afterRaw = { ...open, as_of: 31, valid_until: 61, session_start_ts: 31, server_remaining_ms: 30_000 };
  const RTT = 80;
  let published: AuthorityResult = before;
  let lastRefresh = 0;
  let gapStart: number | null = null;
  let gap = 0;
  for (let mono = 0; mono <= 4_000; mono += 1_000) {
    if (published.state === "available" && mono >= published.expiresMono) {
      published = { state: "unavailable", reason: "authority_expired" };
    }
    if (sessionAuthorityRefreshDue(published, mono, lastRefresh)) {
      lastRefresh = mono;
      gapStart ??= mono;
      published = receiveSessionAuthority(afterRaw, "NAS", mono, mono + RTT);
      assert.equal(published.state, "available");
      gap = mono + RTT - gapStart;
    }
  }
  // The pre-r3 logic waited 3 seconds after the boundary and left a ~2s hole.
  assert.ok(gap <= RTT + 1_000, `gap=${gap}ms`);
});

test("browser Date.now skew of +/-6h and +/-24h never changes display or order (#61 4)", async () => {
  const savedNow = Date.now;
  try {
    for (const skew of [-6 * 3600_000, 6 * 3600_000, -24 * 3600_000, 24 * 3600_000]) {
      Date.now = () => (base.as_of as number) * 1000 + skew;
      const raw = withRemaining(byId("open"), 1000);
      const received = receiveSessionAuthority(raw, "NAS", 0, 250);
      assert.equal(received.state, "available", `skew ${skew}`);
      assert.equal(receiveDisplaySessionAuthority(raw, "NAS", 0, 250).state, "available", `display ${skew}`);
      if (received.state === "available") assert.equal(received.expiresMono, 1000);
      let mono = 0;
      const lifetime = new SessionAuthorityLifetime(() => mono, () => Date.now(), async () => raw, receiveDisplaySessionAuthority);
      assert.equal((await lifetime.refresh("NAS")).state, "available");
      assert.equal(lifetime.orderValue().state, "available");
      mono = 1000;
      assert.equal(lifetime.orderValue().state, "unavailable");
    }
  } finally { Date.now = savedNow; }
  assert.equal(receiveDisplaySessionAuthority(base, "NAS", 1, 0).state, "unavailable");
  assert.equal(receiveDisplaySessionAuthority(base, "NAS", 0, NaN).state, "unavailable");
});
