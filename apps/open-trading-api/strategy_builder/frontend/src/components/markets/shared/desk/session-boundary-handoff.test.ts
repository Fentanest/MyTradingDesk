/** Boundary authority handoff: display crosses the session boundary without a
 * "현재 세션 확인 불가" blink, while order authority stays fail-closed until a
 * fresh server response arrives. Synthetic wire values; no network. */
import "@/test-support/network-isolation";
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import {
  advanceDisplayAuthority,
  decodeSessionAuthority,
  receiveSessionAuthority,
  SessionAuthorityLifetime,
  sessionAuthorityRefreshDue,
  type SessionAuthority,
} from "@/lib/api/session-authority";

const cases = JSON.parse(readFileSync("../../contracts/fixtures/session-authority-v1/wire.json", "utf8")).cases as {
  id: string;
  response: Record<string, unknown>;
}[];
const open = cases.find(({ id }) => id === "open")!.response as Record<string, unknown> & {
  as_of: number;
  valid_until: number;
};

// at = 1000, boundary at 1010 (10s RTT-free remainder), next clipped to 1030.
const AS_OF = 1000;
const BOUNDARY = 1010;
const parent = {
  ...open, as_of: AS_OF, valid_until: BOUNDARY, active_session: "daytime",
  session_start_ts: 900, server_remaining_ms: 10_000,
};
const next = {
  ...open, as_of: BOUNDARY, valid_until: AS_OF + 30, active_session: "premarket",
  session_start_ts: BOUNDARY,
};
const raw = { ...parent, next_authority: next };

const available = (result: ReturnType<SessionAuthorityLifetime["value"]>) => {
  assert.equal(result.state, "available");
  return result as Extract<typeof result, { state: "available" }>;
};

test("decoder accepts only a one-level handoff at the cut boundary inside the horizon", () => {
  const decoded = decodeSessionAuthority(raw, "NAS");
  assert.ok(decoded);
  assert.equal(decoded.next_authority?.active_session, "premarket");
  assert.ok(Object.isFrozen(decoded.next_authority));
  const unknown = {
    ...next, state: "unknown", calendar_state: null, basis: null, trading_date: null,
    active_session: null, session_start_ts: null, slot_generation: null,
    calendar_generation: null, authority_generation: null,
  };
  const rejects: [string, Record<string, unknown>][] = [
    ["as-of-not-boundary", { ...next, as_of: BOUNDARY + 1 }],
    ["beyond-horizon", { ...next, valid_until: AS_OF + 31 }],
    ["not-open-or-closed", unknown],
    ["nested-handoff", { ...next, next_authority: next }],
    ["wrong-exchange", { ...next, exchange: "NYS" }],
  ];
  for (const [name, bad] of rejects) {
    assert.equal(decodeSessionAuthority({ ...parent, next_authority: bad }, "NAS"), null, name);
  }
  // A handoff is meaningless on an undecided parent and must be rejected.
  const unknownParent = {
    ...open, as_of: AS_OF, valid_until: BOUNDARY, state: "unknown",
    reason: "calendar_unverified", active_session: null, trading_date: null,
    session_start_ts: null, calendar_state: null, basis: null, slot_generation: null,
    calendar_generation: null, authority_generation: null, next_authority: next,
  };
  assert.equal(decodeSessionAuthority(unknownParent, "NAS"), null, "parent-unknown");
});

test("boundary timeline keeps display seamless while orders stay fail-closed", async () => {
  let mono = 0;
  let currentRaw: unknown = raw;
  const lifetime = new SessionAuthorityLifetime(() => mono, undefined, async () => currentRaw);
  const pending = lifetime.refresh("NAS");
  mono = 20; // whole monotonic RTT crossed
  const initial = available(await pending);
  assert.equal(initial.authority.active_session, "daytime");
  assert.equal(initial.expiresMono, 10_000);
  assert.equal(initial.handoff?.startsMono, 10_020);
  assert.equal(initial.handoff?.expiresMono, 30_000);
  assert.equal(initial.handoff?.authority.server_remaining_ms, 0);

  mono = 9_999;
  assert.equal(available(lifetime.value()).authority.active_session, "daytime");
  assert.equal(available(lifetime.orderValue()).authority.active_session, "daytime");

  // RTT-wide gap after the boundary: display holds the old session (no blink),
  // orders are already withdrawn.
  mono = 10_000;
  const gap = available(lifetime.value());
  assert.equal(gap.authority.active_session, "daytime");
  assert.deepEqual(lifetime.orderValue(), { state: "unavailable", reason: "authority_expired" });
  assert.equal(sessionAuthorityRefreshDue(gap, mono, 9_000, lifetime.orderValue()), false);

  // The server is guaranteed past the boundary: display promotes without a gap,
  // orders stay unavailable, and the next request is immediate.
  mono = 10_020;
  const promoted = available(lifetime.value());
  assert.equal(promoted.authority.active_session, "premarket");
  assert.equal(promoted.fromHandoff, true);
  assert.equal(promoted.expiresMono, 30_000);
  assert.deepEqual(lifetime.orderValue(), { state: "unavailable", reason: "authority_expired" });
  assert.equal(sessionAuthorityRefreshDue(promoted, mono, 10_019, lifetime.orderValue()), true);

  // The follow-up server response restores both display and order authority.
  currentRaw = { ...next, server_remaining_ms: 30_000 };
  mono = 10_030;
  const followUp = lifetime.refresh("NAS");
  mono = 10_050;
  await followUp;
  const confirmed = available(lifetime.value());
  assert.equal(confirmed.authority.active_session, "premarket");
  assert.equal(confirmed.fromHandoff, undefined);
  assert.equal(available(lifetime.orderValue()).authority.active_session, "premarket");
});

test("no handoff, unresponsive server, or a clock reversal still fails closed", async () => {
  // No next_authority: the boundary withdraws display and order together.
  let mono = 0;
  const plain = new SessionAuthorityLifetime(() => mono, undefined, async () => parent);
  const plainPending = plain.refresh("NAS");
  mono = 20;
  await plainPending;
  mono = 10_000;
  assert.deepEqual(plain.value(), { state: "unavailable", reason: "authority_expired" });
  assert.deepEqual(plain.orderValue(), { state: "unavailable", reason: "authority_expired" });

  // The handoff display expires if no server response arrives in time.
  let handoffMono = 0;
  const handoff = new SessionAuthorityLifetime(() => handoffMono, undefined, async () => raw);
  const handoffPending = handoff.refresh("NAS");
  handoffMono = 20;
  await handoffPending;
  handoffMono = 30_000;
  assert.deepEqual(handoff.value(), { state: "unavailable", reason: "authority_expired" });
  assert.deepEqual(handoff.orderValue(), { state: "unavailable", reason: "authority_expired" });

  // A monotonic reversal withdraws the handoff entirely.
  handoffMono = -1;
  assert.deepEqual(handoff.value(), { state: "unavailable", reason: "authority_expired_or_clock_anomaly" });
  assert.deepEqual(handoff.orderValue(), { state: "unavailable", reason: "authority_expired_or_clock_anomaly" });
});

test("receive attaches a conservative handoff and freezes the next section", () => {
  const received = available(receiveSessionAuthority(raw, "NAS", 0, 20));
  assert.equal(received.expiresMono, 10_000);
  const handoff = received.handoff!;
  assert.equal(handoff.startsMono, 10_020);
  assert.equal(handoff.expiresMono, 30_000);
  assert.equal(handoff.authority.server_remaining_ms, 0);
  assert.ok(Object.isFrozen(handoff));
  assert.ok(Object.isFrozen(handoff.authority));
  // Direct calls with a non-finite clock fail closed without the lifetime path.
  assert.deepEqual(advanceDisplayAuthority(received, NaN, false), { state: "unavailable", reason: "authority_expired" });
  // A handoff whose next lifetime is shorter than the crossed RTT outline is
  // not attached; the response is still valid on its own terms.
  const near = { ...parent, valid_until: AS_OF + 29, server_remaining_ms: 29_000 };
  const none = available(receiveSessionAuthority(
    { ...near, next_authority: { ...next, as_of: AS_OF + 29, valid_until: AS_OF + 30 } },
    "NAS", 0, 5_000,
  ));
  assert.equal(none.handoff, undefined);
  const typecheck: SessionAuthority | null = decodeSessionAuthority(raw, "NAS");
  assert.ok(typecheck);
});
