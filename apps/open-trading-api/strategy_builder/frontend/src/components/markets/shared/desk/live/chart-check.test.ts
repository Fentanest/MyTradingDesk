import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { chartRunDecision, acceptsApiGeneration, formingRenewEligible, periodicOutcome, responseStillCurrent, usChartCheckIntervalMs } from "./chart-check";
import { reconcileSessionForming } from "./session-forming";
import { formingSocketTail } from "./forming-socket-tail";
import type { DeskSessionFormingBar } from "./types";
import { decodePeriodicCheck } from "@/lib/api/periodic-check";

const check = (state: string) => decodePeriodicCheck({
  contract: "uc4_periodic_check_v1", state, reason: "chart_validation_budget_exhausted",
  prior_request_generation: 10, api_authority_before: 600,
  corrected: { matched: 0, price_mismatch: 0, api_only: 0, prior_only: 0 },
});

test("UC-4 focused chart interval and hidden tab", () => {
  assert.equal(usChartCheckIntervalMs(undefined), 180_000);
  assert.equal(usChartCheckIntervalMs("240"), 240_000);
  assert.equal(usChartCheckIntervalMs("12"), 180_000);
  assert.deepEqual(chartRunDecision({ hidden: true, inFlight: false, trigger: "interval", periodicEnabled: true }), { run: false, reason: "hidden" });
  assert.deepEqual(chartRunDecision({ hidden: false, inFlight: false, trigger: "interval", periodicEnabled: true }), { run: true, validation: "periodic", formingRenew: false });
  assert.deepEqual(chartRunDecision({ hidden: false, inFlight: false, trigger: "visibility", periodicEnabled: true }), { run: true, validation: "periodic", formingRenew: false });
  assert.deepEqual(chartRunDecision({ hidden: false, inFlight: false, trigger: "interval", pending: "session_transition", periodicEnabled: true }), { run: true, validation: "session_transition", formingRenew: false });
  assert.deepEqual(chartRunDecision({ hidden: false, inFlight: false, trigger: "interval", pending: "reconnect", periodicEnabled: true }), { run: true, validation: "reconnect", formingRenew: false });
  assert.deepEqual(chartRunDecision({ hidden: false, inFlight: false, trigger: "renew", periodicEnabled: true }), { run: true, formingRenew: true });
});

test("UC-4 skipped and unconnected checks keep display and boundary", () => {
  for (const state of ["skipped", "prefix_not_connected", "error"]) {
    assert.equal(periodicOutcome(check(state), "periodic").retain, true, state);
  }
  assert.equal(periodicOutcome(check("applied"), "periodic").retain, false);
  assert.equal(periodicOutcome(check("full_recompletion"), "periodic").retain, false);
  for (const reason of ["api_error", "chart_validation_budget_exhausted", "pagination_incomplete", "session_start_not_reached"]) {
    assert.equal(periodicOutcome(null, "periodic", reason).retain, true, reason);
  }
  assert.equal(periodicOutcome(null, "periodic", "no_trades_or_not_provided").retain, false);
  assert.equal(periodicOutcome(null, "periodic", null, true).retain, true);
});

test("UC-4 switched symbol and late HTTP generation cannot apply", () => {
  assert.equal(responseStillCurrent({code:"AAPL",session:"pre",generation:1}, {code:"MSFT",session:"pre",generation:1}, false), false);
  assert.equal(responseStillCurrent({code:"AAPL",session:"pre",generation:1}, {code:"AAPL",session:"regular",generation:1}, false), false);
  assert.equal(responseStillCurrent({code:"AAPL",session:"pre",generation:1}, {code:"AAPL",session:"pre",generation:2}, false), false);
  assert.equal(acceptsApiGeneration({code:"AAPL",generation:20}, "AAPL", 19), false);
  assert.equal(acceptsApiGeneration({code:"AAPL",generation:20}, "AAPL", 21), true);
});

test("UC-4 failed periodic check followed by renewal keeps the D value and held socket tail", () => {
  const first = {
    symbol: "AAPL", state: "available", kind: "own_feed_aggregate", connection: "ok",
    identityKey: "pre:2026-09-09", evidenceGeneration: "api:20", session: "premarket",
    sessionStartTs: 300, nextBoundaryTs: 1200, apiAuthorityBefore: 600,
    priceBasis: "raw", requestGeneration: 10, asOf: 610,
    bar: { time: 0, open: 100, high: 102, low: 99, close: 101, volume: 10 },
    hasServerLifetime: true, deadlineMonoMs: 1000,
  } as DeskSessionFormingBar;
  const held = formingSocketTail(first, null, {
    code: "AAPL", axis: "premarket", priceBasis: "raw", tradeTs: 611,
    tsSec: 611, price: 103, tradeVolume: 2,
  }, "AAPL");
  assert.equal(held?.volume, 12);
  assert.equal(periodicOutcome(null, "periodic", "parsing_failed").retain, true);
  const renewed = { ...first, requestGeneration: 12, asOf: 650, deadlineMonoMs: 2000 };
  const shown = reconcileSessionForming(first, renewed, { symbol: "AAPL", timeframe: "D" }, 1100);
  assert.equal(shown?.bar?.volume, 10);
  assert.equal(formingRenewEligible(shown, "D"), true);
  const next = formingSocketTail(shown, held, {
    code: "AAPL", axis: "premarket", priceBasis: "raw", tradeTs: 651,
    tsSec: 651, price: 104, tradeVolume: 3,
  }, "AAPL");
  assert.equal(next?.volume, 15);
  assert.equal(next?.formingTailKey, held?.formingTailKey);
});
