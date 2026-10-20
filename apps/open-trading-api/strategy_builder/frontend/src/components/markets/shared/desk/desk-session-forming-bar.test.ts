/**
 * N15-R3-2 — the D forming object is the server envelope, consumed as-is.
 * No browser authority/clock composes it; every response replaces it whole.
 */
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

import {
  decodeSessionForming,
  SESSION_FORMING_CONTRACT,
  SESSION_FORMING_FIELDS,
  sessionFormingCacheUsable,
  setSessionFormingClockForTest,
} from "@/lib/api/session-forming";
import type { DeskSessionFormingBar } from "./live/types";
import {
  connectionLostSessionForming,
  expireSessionForming,
  reconcileSessionForming,
  sessionFormingBadge,
  sessionFormingExpiryDelay,
  sessionFormingFromServer,
} from "./live/session-forming";
import { usChartRequestsForming } from "./live/us";

const RECEIVED = 5_000_000; // monotonic (performance.now) ms, arbitrary
let mono = RECEIVED;
setSessionFormingClockForTest(() => mono);
const SERVED = 1_788_000_000; // server seconds

function block(extra: Record<string, unknown> = {}) {
  return {
    contract: SESSION_FORMING_CONTRACT,
    gateway_contract: SESSION_FORMING_CONTRACT,
    served_at: SERVED,
    served_at_ms: SERVED * 1_000,
    schema_version: 1,
    identity: {
      schema: 1,
      symbol: "AAPL",
      period: "D",
      trading_date: "2026-09-09",
      session_code: "regular",
      session_start_ts: SERVED - 600,
      authority_generation: "c".repeat(64),
    },
    identity_key: "k-regular",
    discard_previous: true,
    session_state: "open",
    attachment: "eligible",
    calendar_generation: "cal",
    slot_generation: "slot",
    as_of: SERVED - 1,
    active_session: "regular",
    trading_date: "2026-09-09",
    next_boundary_ts: SERVED + 3600,
    forming_bar: { time: 1788912000, open: 100, high: 104, low: 99, close: 103, volume: 20 },
    state: "forming",
    reason: "provider_unsettled",
    bar_kind: "provider_unsettled",
    price_basis: "official_regular",
    window_start: SERVED - 600,
    window_end: SERVED + 3600,
    observed_one_minute_count: null,
    verified_no_trade_count: null,
    required_prefix_count: null,
    evidence_generation: null,
    data_as_of: null,
    data_as_of_reason: "provider_data_as_of_unreported",
    observed_at: SERVED - 5,
    valid_until: SERVED + 20,
    retry_at: SERVED + 20,
    diagnostics: null,
    supply: {
      source: "g3204", state: "unknown", reason: null, window_id: null, window_start: null,
      window_end: null, policy_revision: null, evidence_sha256: null,
    },
    ...extra,
  };
}

const decode = (raw: unknown, receivedMono = RECEIVED, requested = true, requestStartMono = receivedMono) =>
  decodeSessionForming(raw, { requested, symbol: "AAPL", requestStartMono, receivedMono });
const display = (raw: unknown, receivedMono = RECEIVED, requestStartMono = receivedMono) =>
  sessionFormingFromServer(decode(raw, receivedMono, true, requestStartMono), "AAPL")!;
const D = { symbol: "AAPL", timeframe: "D" };

test("N15-R3-2 regular/after provider D is the server object, display-only", () => {
  for (const [kind, reason] of [
    ["provider_unsettled", "provider_unsettled"],
    ["quote_seed", "quote_seed_provisional"],
  ] as const) {
    const f = display(block({ bar_kind: kind, reason }));
    assert.equal(f.state, "available");
    assert.equal(f.displayOnly, true);
    assert.equal(f.kind, kind);
    assert.equal(f.priceBasis, "official_regular");
    assert.equal(f.bar?.close, 103);
    assert.equal(f.bar?.time, 1788912000);
    // Server never had a trade-through time: null + reason, not receipt time.
    assert.equal(f.dataAsOf, null);
    assert.equal(f.dataAsOfReason, "provider_data_as_of_unreported");
    assert.equal(f.capability, "confirmed");
  }
});

test("N15-R3-2 legacy server / old gateway / other contract never activate", () => {
  for (const [raw, reason] of [
    [undefined, "server_capability_missing"],
    [{ ...block(), gateway_contract: undefined }, "gateway_capability_missing"],
    [{ ...block(), served_at: undefined }, "gateway_capability_missing"],
    [{ ...block(), contract: "n15_f3_session_forming_v0" }, "contract_mismatch"],
    [{ ...block(), forming_bar: { time: 1, open: "x" } }, "forming_invalid"],
    [{ ...block(), identity: { ...block().identity, symbol: "MSFT" } }, "forming_invalid"],
  ] as const) {
    const f = display(raw);
    assert.equal(f.state, "unavailable", reason);
    assert.equal(f.reason, reason);
    assert.equal(f.bar, null);
    assert.equal(f.capability, "unconfirmed");
    assert.equal(sessionFormingExpiryDelay(f, RECEIVED), null, "no refresh loop");
  }
});

test("N15-R3-2 D not entered: W/M/Y/minute never request or carry F", () => {
  assert.equal(usChartRequestsForming("D"), true);
  for (const period of ["W", "M", "Y", "1m", "3m"]) {
    assert.equal(usChartRequestsForming(period), false, period);
  }
  assert.equal(decode(block(), RECEIVED, false), null);
  const f = display(block());
  for (const timeframe of ["W", "M", "Y", "1m"]) {
    assert.equal(reconcileSessionForming(f, f, { symbol: "AAPL", timeframe }), null);
  }
});

test("N15-R3-2 identity change replaces F wholesale; no shallow merge survives", () => {
  const regular = display(block());
  const own = display(block({
    identity: { ...block().identity, session_code: "after", session_start_ts: SERVED + 1 },
    identity_key: "k-after",
    as_of: SERVED + 2,
    forming_bar: null,
    state: "unavailable",
    reason: "provider_current_bar_missing_retryable",
    observed_at: null,
  }));
  const next = reconcileSessionForming(regular, own, D)!;
  assert.equal(next, own);
  assert.equal(next.bar, null);
  assert.equal(next.observedAt, null);
  assert.equal(next.identityKey, "k-after");
  // Identity-less error block (server Err) also discards the old value.
  const err = display(block({ identity: null, identity_key: null, as_of: SERVED + 3, forming_bar: null,
    state: "unavailable", reason: "calendar_unknown" }));
  const afterErr = reconcileSessionForming(regular, err, D)!;
  assert.equal(afterErr.bar, null);
  assert.equal(afterErr.identityKey, null);
  assert.equal(afterErr.tradingDate, null);
});

test("N15-R3-2 late success/other symbol rejected; failure shows connection lost", () => {
  const current = display(block({ as_of: SERVED + 10 }));
  const late = display(block({ as_of: SERVED + 5, identity_key: "k-old" }));
  assert.equal(reconcileSessionForming(current, late, D), current);
  const other = sessionFormingFromServer(decode(block()), "MSFT");
  assert.equal(reconcileSessionForming(current, other, D), current);
  assert.equal(reconcileSessionForming(current, other, { symbol: "MSFT", timeframe: "D" }), other);
  const lost = connectionLostSessionForming(current)!;
  assert.equal(lost.connection, "lost");
  assert.equal(lost.bar, null);
  assert.equal(lost.state, "unavailable");
  assert.equal(lost.reason, "connection_lost");
  assert.equal(sessionFormingExpiryDelay(lost, RECEIVED), null);
  // A newer server snapshot after reconnect is accepted wholesale.
  const fresh = display(block({ as_of: SERVED + 11 }));
  assert.equal(reconcileSessionForming(lost, fresh, D), fresh);
});

test("N15-R3-2 browser wall-clock skew is never consulted (monotonic lifetime)", () => {
  const realNow = Date.now;
  try {
    for (const skewHours of [-14, -5, 0, 9, 14]) {
      Date.now = () => 1_800_000_000_000 + skewHours * 3_600_000;
      mono = RECEIVED;
      const f = display(block());
      assert.equal(f.state, "available", `${skewHours}h`);
      assert.equal(f.deadlineMonoMs, RECEIVED + 20_000);
      assert.equal(sessionFormingExpiryDelay(f), 20_000);
      assert.equal(sessionFormingExpiryDelay(f, RECEIVED + 19_999), 1);
      assert.equal(sessionFormingExpiryDelay(f, RECEIVED + 25_000), 0);
    }
  } finally {
    Date.now = realNow;
  }
});

// R32-01: gateway->browser transit (and slow body receipt) is subtracted.
test("N15-R3-2 F valid at gateway send but expired on arrival is not revived", () => {
  // served_at = S, valid_until = S+2; the request took 3s of monotonic time.
  const late = display(block({ valid_until: SERVED + 2 }), RECEIVED, RECEIVED - 3_000);
  assert.equal(late.bar, null);
  assert.equal(late.state, "stale");
  assert.equal(late.reason, "authority_expired");
  assert.equal(late.hasServerLifetime, false);
  // A 20s lifetime after a 3s request keeps only 17s (conservative bound).
  const slow = display(block(), RECEIVED, RECEIVED - 3_000);
  assert.equal(slow.state, "available");
  assert.equal(slow.deadlineMonoMs, RECEIVED + 17_000);
  // Re-validation on application: a resolved series applied after its
  // monotonic deadline (delayed success / cache / re-entry) is expired.
  mono = RECEIVED + 17_000;
  const applied = reconcileSessionForming(null, slow, D)!;
  assert.equal(applied.bar, null);
  assert.equal(applied.state, "stale");
  mono = RECEIVED;
});

// R32-02: a backwards wall-clock adjustment after receipt revives nothing.
test("N15-R3-2 wall-clock rewind after receipt cannot extend F or its cache", () => {
  const realNow = Date.now;
  try {
    Date.now = () => 1_800_000_000_000;
    mono = RECEIVED;
    const raw = decode(block())!;
    const f = sessionFormingFromServer(raw, "AAPL")!;
    // 25s of real (monotonic) time pass, then the wall clock jumps back 1h.
    mono = RECEIVED + 25_000;
    Date.now = () => 1_800_000_000_000 - 3_600_000 + 25_000;
    assert.equal(sessionFormingCacheUsable(raw), false);
    assert.equal(sessionFormingExpiryDelay(f), 0);
    assert.equal(reconcileSessionForming(null, f, D)!.bar, null);
    // A wall-clock jump forward does not shorten it either.
    mono = RECEIVED + 1_000;
    Date.now = () => 1_800_000_000_000 + 3_600_000;
    assert.equal(sessionFormingCacheUsable(raw), true);
    assert.equal(sessionFormingExpiryDelay(f), 19_000);
  } finally {
    Date.now = realNow;
    mono = RECEIVED;
  }
});

// R32-01 residual: second-floored served_at must never add lifetime.
test("N15-R3-2 sub-second serve instant is honored, never rounded into extra lifetime", () => {
  // Served at S.999 with valid_until = S+1: exactly 1 ms remains.
  const edge = decode(block({ served_at_ms: SERVED * 1_000 + 999, valid_until: SERVED + 1 }))!;
  assert.equal(edge.deadlineMonoMs, RECEIVED + 1);
  assert.equal(edge.state, "forming");
  // The same fast response that took 1 ms is already expired on arrival.
  const fast = sessionFormingFromServer(
    decode(block({ served_at_ms: SERVED * 1_000 + 999, valid_until: SERVED + 1 }), RECEIVED, true, RECEIVED - 1),
    "AAPL",
  )!;
  assert.equal(fast.bar, null);
  assert.equal(fast.state, "stale");
  // Second precision only (older gateway field set): assume the end of the
  // floored second (S.999), never its start.
  const legacy: Record<string, unknown> = { ...block({ valid_until: SERVED + 1 }) };
  delete legacy.served_at_ms;
  assert.equal(decode(legacy)!.deadlineMonoMs, RECEIVED + 1);
  // An inconsistent millisecond stamp is not trusted to extend the lifetime.
  const skewedMs = decode(block({ served_at_ms: (SERVED - 5) * 1_000, valid_until: SERVED + 1 }))!;
  assert.equal(skewedMs.deadlineMonoMs, RECEIVED + 1);
});

// R32-03: one response contract for every layer.
test("N15-R3-2 a block missing any minimal field is rejected, not normalized", () => {
  for (const field of SESSION_FORMING_FIELDS) {
    if (field === "contract") continue;
    const raw: Record<string, unknown> = { ...block() };
    delete raw[field];
    const f = display(raw);
    assert.equal(f.reason, "forming_shape_incomplete", field);
    assert.equal(f.bar, null, field);
  }
});

test("N15-R3-2 a block already past valid_until at serve time is not shown", () => {
  const f = display(block({ valid_until: SERVED }));
  assert.equal(f.bar, null);
  assert.equal(f.state, "stale");
  assert.equal(f.reason, "authority_expired");
  assert.equal(sessionFormingExpiryDelay(f, RECEIVED), null);
  const expired = expireSessionForming(display(block()));
  assert.equal(expired.bar, null);
  assert.equal(expired.state, "stale");
  assert.equal(expired.dataAsOf, null);
});

test("N15-R3-2 own-feed prefix keeps counts, window and diagnostics", () => {
  const f = display(block({
    identity: { ...block().identity, session_code: "daytime" },
    active_session: "daytime",
    bar_kind: "own_feed_aggregate",
    price_basis: "raw",
    state: "unavailable",
    reason: "missing_prefix_evidence",
    forming_bar: null,
    observed_one_minute_count: 0,
    verified_no_trade_count: 0,
    required_prefix_count: 241,
    data_as_of: null,
    data_as_of_reason: "prefix_not_fully_verified",
    diagnostics: { requested_dates: ["20260914", "20260915"], reached_start: null, reached_end: null,
      stop_reason: "evidence_unavailable_not_fetched", pages: 0,
      unacquired: [{ window_start: 1, window_end: 2 }] },
  }));
  assert.equal(f.state, "unavailable");
  assert.equal(f.kind, "own_feed_aggregate");
  assert.equal(f.requiredPrefixCount, 241);
  assert.equal(f.diagnostics?.stopReason, "evidence_unavailable_not_fetched");
  assert.deepEqual(f.diagnostics?.unacquired, [{ windowStart: 1, windowEnd: 2 }]);
  const noTrade = display(block({ state: "no_trade", forming_bar: null, bar_kind: "own_feed_aggregate" }));
  assert.equal(noTrade.state, "no_trade");
  assert.equal(noTrade.bar, null);
});

test("N15-R3-2 hook wiring: replace, connection-lost, expiry refresh; D-only render", () => {
  const hook = readFileSync(new URL("./live/useDeskLiveData.ts", import.meta.url), "utf8");
  // apply(): candles replace F wholesale through reconcile (no merge path).
  assert.match(hook, /sessionFormingBar: reconcileSessionForming\(\s*prev\.sessionFormingBar,\s*overlayPatch\.sessionFormingBar,/);
  // fail(): a failed candles poll marks the connection lost.
  assert.match(hook, /if \(domain === "candles"\) \{\s*setOverlay\(\(prev\) =>\s*prev\.sessionFormingBar\s*\?\s*\{ \.\.\.prev, sessionFormingBar: connectionLostSessionForming/);
  // Expiry consumes the server lifetime and requests one fresh snapshot.
  assert.match(hook, /sessionFormingExpiryDelay\(sessionFormingBar\)/);
  assert.match(hook, /sessionFormingBar: expireSessionForming\(target\)/);
  assert.match(hook, /\[ready, candleSession, timeframe, adapter, runDomain, candleRefreshTick, usAuthority\?\.authority_generation\]/);
  const panel = readFileSync(new URL("./DeskChartPanel.tsx", import.meta.url), "utf8");
  // N15-R3-5 moved the D today-cell styling into the tested pure render
  // (`live/forming-render.ts`); the panel renders its output as-is.
  assert.match(panel, /deskFormingRender\(\{\s*rows,\s*forming: sessionFormingBar,\s*timeframe,/);
  assert.match(panel, /candleRef\.current\.setData\(formingRender\.candles as never\);/);
  // N15-R3-3: the badge text/tone comes from the tested pure helper; only the
  // `current` tone gets the LIVE (up) class.
  assert.match(panel, /const badge = sessionFormingBadge\(sessionFormingBar\);/);
  assert.match(panel, /badge\.tone === "current" \? "ds-badge--up" : "ds-badge--muted"/);
  const helper = readFileSync(new URL("./live/session-forming.ts", import.meta.url), "utf8");
  assert.match(helper, /연결 단절 · 상태 미확인/);
});

// Keep a structural witness that the object is display-only data.
const _typeWitness: DeskSessionFormingBar["displayOnly"] = true;
void _typeWitness;

/* ── N15-R3-3 (F-4): supply pause ─────────────────────────────────────── */

const PREFIX_END = SERVED - 600;
const PAUSE_SUPPLY = {
  source: "g3203",
  state: "supply_unavailable",
  reason: "g3203_preserved_sample_daytime_supply_gap",
  window_id: "nflx-20260807-daytime",
  window_start: PREFIX_END,
  window_end: SERVED + 600,
  policy_revision: "n15-e-supply-v1-nflx-20260806-07",
  evidence_sha256: "e".repeat(64),
};

function pausedBlock(extra: Record<string, unknown> = {}) {
  return block({
    identity: { ...block().identity, session_code: "daytime" },
    active_session: "daytime",
    bar_kind: "own_feed_aggregate",
    price_basis: "raw",
    state: "supply_paused",
    reason: "last_observed_prefix",
    forming_bar: { time: 1788912000, open: 100, high: 104, low: 99, close: 101, volume: 7 },
    window_start: PREFIX_END - 3_600,
    window_end: PREFIX_END,
    observed_one_minute_count: 60,
    verified_no_trade_count: 0,
    required_prefix_count: 60,
    evidence_generation: "g".repeat(64),
    data_as_of: PREFIX_END,
    data_as_of_reason: null,
    observed_at: SERVED - 1,
    supply: PAUSE_SUPPLY,
    ...extra,
  });
}

test("N15-R3-3 supply_paused keeps the last verified prefix out of the current value", () => {
  const f = display(pausedBlock());
  assert.equal(f.state, "supply_paused");
  assert.equal(f.reason, "last_observed_prefix");
  // Not the current value: `bar` is empty, the prefix lives in its own field.
  assert.equal(f.bar, null);
  assert.equal(f.lastObservedPrefix?.close, 101);
  assert.equal(f.lastObservedPrefix?.time, 1788912000);
  // Never paintable by live ticks.
  assert.equal(f.lastObservedPrefix?.unsettled, undefined);
  assert.ok(Object.isFrozen(f.lastObservedPrefix));
  // The preserved window/data_as_of are kept; observed_at is not a trade time.
  assert.equal(f.windowEnd, PREFIX_END);
  assert.equal(f.dataAsOf, PREFIX_END);
  assert.equal(f.observedAt, SERVED - 1);
  assert.notEqual(f.dataAsOf, f.observedAt);
  assert.equal(f.evidenceGeneration, "g".repeat(64));
  assert.equal(f.supply?.source, "g3203");
  assert.equal(f.supply?.state, "supply_unavailable");
  assert.equal(f.supply?.windowId, "nflx-20260807-daytime");
  // Excluded from LIVE/current styling; "공급 중단" + reason, never a no-trade
  // or market-closure claim.
  const badge = sessionFormingBadge(f);
  assert.equal(badge.tone, "muted");
  assert.match(badge.text, /공급 중단/);
  assert.equal(f.supply?.reason, "g3203_preserved_sample_daytime_supply_gap");
  assert.doesNotMatch(badge.text, /g3203_preserved_sample_daytime_supply_gap/);
  assert.match(badge.text, /현재값 아님/);
  assert.doesNotMatch(badge.text, /체결 없음|무체결|휴장|마감/);
});

test("N15-R3-3 a pause without a verified prefix has no value at all", () => {
  const f = display(pausedBlock({
    reason: "no_observed_prefix",
    forming_bar: null,
    window_start: null,
    window_end: null,
    data_as_of: null,
    data_as_of_reason: "no_observed_prefix",
    evidence_generation: null,
  }));
  assert.equal(f.state, "supply_paused");
  assert.equal(f.bar, null);
  assert.equal(f.lastObservedPrefix, null);
  assert.equal(f.dataAsOf, null);
  assert.equal(f.dataAsOfReason, "no_observed_prefix");
  const badge = sessionFormingBadge(f);
  assert.equal(badge.tone, "muted");
  assert.match(badge.text, /관측 구간 없음/);
  assert.doesNotMatch(badge.text, /체결 없음|무체결|휴장/);
  // A value sent with a non-prefix reason is still not shown as a prefix.
  const odd = display(pausedBlock({ reason: "other" }));
  assert.equal(odd.state, "supply_paused");
  assert.equal(odd.lastObservedPrefix, null);
});

test("N15-R3-3 the client never invents a pause; unknown states still fold to unavailable", () => {
  for (const extra of [
    // No policy statement, or not the own-feed kind: not a pause.
    { supply: { ...PAUSE_SUPPLY, state: "unknown" } },
    { supply: null },
    { bar_kind: "provider_unsettled" },
    { identity: null, identity_key: null },
    // A future/unknown server state.
    { state: "future_state" },
  ]) {
    const f = display(pausedBlock(extra));
    assert.equal(f.state, "unavailable", JSON.stringify(extra));
    assert.equal(f.bar, null);
    assert.equal(f.lastObservedPrefix, null);
    assert.equal(sessionFormingBadge(f).tone, "muted");
  }
  // A block without the new minimal field is rejected as a whole.
  const raw: Record<string, unknown> = { ...pausedBlock() };
  delete raw.supply;
  assert.equal(display(raw).reason, "forming_shape_incomplete");
});

test("N15-R3-3 expiry, connection loss and a new identity drop the paused prefix", () => {
  const f = display(pausedBlock());
  const expired = expireSessionForming(f);
  assert.equal(expired.state, "stale");
  assert.equal(expired.lastObservedPrefix, null);
  const lost = connectionLostSessionForming(f)!;
  assert.equal(lost.lastObservedPrefix, null);
  assert.equal(sessionFormingBadge(lost).tone, "muted");
  // Expired on arrival: nothing preserved is shown.
  const late = display(pausedBlock({ valid_until: SERVED }));
  assert.equal(late.state, "stale");
  assert.equal(late.lastObservedPrefix, null);
  // Session change (04:00 premarket): the whole object is replaced.
  const next = display(block({
    identity: { ...block().identity, session_code: "premarket", session_start_ts: SERVED + 1 },
    identity_key: "k-premarket",
    active_session: "premarket",
    as_of: SERVED + 2,
    forming_bar: null,
    state: "unavailable",
    reason: "missing_prefix_evidence",
    bar_kind: "own_feed_aggregate",
    supply: { ...PAUSE_SUPPLY, source: "g3203", state: "unknown", reason: null, window_id: null },
  }));
  const applied = reconcileSessionForming(f, next, D)!;
  assert.equal(applied.identityKey, "k-premarket");
  assert.equal(applied.lastObservedPrefix, null);
  assert.equal(applied.bar, null);
});

test("N15-R3-3 provider D keeps its name in every session (not an after-hours cumulative)", () => {
  for (const session of ["regular", "after"] as const) {
    const f = display(block({
      identity: { ...block().identity, session_code: session },
      active_session: session,
      reason: "provider_unsettled",
    }));
    assert.equal(f.state, "available", session);
    assert.equal(f.supply?.source, "g3204");
    assert.equal(f.supply?.state, "unknown");
    const badge = sessionFormingBadge(f);
    assert.equal(badge.tone, "current");
    assert.match(badge.text, /정규장 잠정값/);
    assert.doesNotMatch(badge.text, /애프터|누적/);
  }
});
