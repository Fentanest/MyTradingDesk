import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { normalizeWatchBotExecutionForm } from "./execution-capabilities";
import { buildInitialFormState } from "@/components/board/watch-bot/useWatchBotJobFormState";
import { buildWatchBotJobRequest } from "./job-payload";
import type { StrategyInfo } from "@/types/signal";

const strategy = { id: "fixture", name: "전략", params: [], source: "local" } as unknown as StrategyInfo;
const configured = {
  ...buildInitialFormState(), orderPriceType: "limit" as const,
  slicingMode: "twap" as const, limitTimeoutSeconds: 30,
  partialFillPolicy: "replace_remaining" as const, maxCancelReplace: 2,
  venueRouting: "best_explicit" as const, fixedVenue: "NXT" as const, fallbackVenue: "KRX" as const,
  krxFeeBps: 0.1, nxtFeeBps: 0.2,
};

test("same support inputs preserve the same execution values and payload for both markets", () => {
  const capabilities = { slicing: true, cancel: true, venue_candidates: ["KRX", "NXT"] as Array<"KRX" | "NXT"> };
  const results = [
    { code: "005930", exchange: "kospi" }, { code: "AAPL", exchange: "NAS" },
  ].map(stock => {
    const values = { ...configured, stocks: [{ ...stock, name: stock.code }] };
    const normalized = normalizeWatchBotExecutionForm(values, capabilities);
    const payload = buildWatchBotJobRequest({ kind: "dry-run", values: { ...values, ...normalized }, strategy,
      params: {}, enabled: false, liveConfirmed: false });
    return { normalized, policy: payload.execution_policy };
  });
  assert.deepEqual(results[0], results[1]);
  assert.equal(results[0].policy?.limit_timeout_seconds, 30);
  assert.equal(results[0].policy?.venue_routing, "best_explicit");
});

test("slicing support does not enable cancellation or explicit venues; unsupported slicing clears", () => {
  const capabilities = { slicing: true, cancel: false, venue_candidates: [] };
  const normalized = normalizeWatchBotExecutionForm(configured, capabilities);
  assert.equal(normalized.slicingMode, "twap");
  assert.equal(normalized.limitTimeoutSeconds, 0);
  assert.equal(normalized.maxCancelReplace, 0);
  assert.equal(normalized.partialFillPolicy, "cancel_remaining");
  assert.equal(normalized.venueRouting, "selected_session");
  assert.equal(normalized.fixedVenue, "");
  assert.equal(normalized.fallbackVenue, "");
  assert.equal(normalized.krxFeeBps, null);
  assert.equal(normalized.nxtFeeBps, null);
  assert.equal("stocks" in normalized, false);
  const request = buildWatchBotJobRequest({ kind: "dry-run", values: { ...configured, ...normalized }, strategy,
    params: {}, enabled: false, liveConfirmed: false });
  assert.equal(request.execution_policy?.slicing_mode, "twap");
  assert.equal(request.execution_policy?.limit_timeout_seconds, null);
  assert.equal(request.execution_policy?.venue_routing, "selected_session");
  assert.equal(normalizeWatchBotExecutionForm(configured, { ...capabilities, slicing: false }).slicingMode, "");
});

test("broker protection follows server support and is cleared in the saved payload", () => {
  const values = { ...configured, useBrokerStop: true };
  const support = { slicing: true, cancel: true, venue_candidates: [] };
  for (const broker_stop of [undefined, false, true]) {
    const normalized = normalizeWatchBotExecutionForm(values, { ...support, broker_stop });
    assert.equal(normalized.useBrokerStop, broker_stop === true);
    const request = buildWatchBotJobRequest({ kind: "dry-run", values: { ...values, ...normalized }, strategy,
      params: {}, enabled: false, liveConfirmed: false });
    assert.equal(request.use_broker_stop, broker_stop === true);
  }
});

test("W3 broker-stop options default off, follow server support and serialize safely", () => {
  const support = { slicing: true, cancel: true, venue_candidates: [] };
  const base = { ...configured, useBrokerStop: true, brokerStopSlippagePct: 0.5 as number | null, brokerStopTrailingRatchet: true };
  const send = (values: Record<string, unknown>) => buildWatchBotJobRequest({ kind: "dry-run", values: values as typeof configured, strategy,
    params: {}, enabled: false, liveConfirmed: false });
  const on = normalizeWatchBotExecutionForm(base, { ...support, broker_stop: true });
  assert.equal(send({ ...base, ...on }).broker_stop_slippage_pct, 0.5);
  assert.equal(send({ ...base, ...on }).broker_stop_trailing_ratchet, true);
  // unsupported combination (kis/us, ls/kr, ls/us): cleared, never sent
  for (const broker_stop of [undefined, false]) {
    const off = normalizeWatchBotExecutionForm(base, { ...support, broker_stop });
    assert.equal(off.brokerStopSlippagePct, null);
    assert.equal(off.brokerStopTrailingRatchet, false);
    const request = send({ ...base, ...off });
    assert.equal(request.broker_stop_slippage_pct, null);
    assert.equal(request.broker_stop_trailing_ratchet, false);
  }
  // blank / zero slippage means 0% (null on the wire), ratchet defaults to false
  const blank = { ...base, brokerStopSlippagePct: null, brokerStopTrailingRatchet: false };
  assert.equal(send(blank).broker_stop_slippage_pct, null);
  assert.equal(send({ ...blank, brokerStopSlippagePct: 0 }).broker_stop_slippage_pct, null);
  assert.equal(send(blank).broker_stop_trailing_ratchet, false);
  // protection off drops both sub-options
  const noStop = { ...base, useBrokerStop: false };
  assert.equal(send(noStop).broker_stop_trailing_ratchet, false);
  assert.equal(send(noStop).broker_stop_slippage_pct, null);
});

test("US cancel support: replace_remaining with zero count sends the core default 1; unsupported (ls/us) clears", () => {
  const values = { ...configured, maxCancelReplace: 0, stocks: [{ code: "AAPL", exchange: "NAS", name: "AAPL" }] };
  const supported = normalizeWatchBotExecutionForm(values, { slicing: true, cancel: true, venue_candidates: [] });
  const payload = buildWatchBotJobRequest({ kind: "dry-run", values: { ...values, ...supported }, strategy,
    params: {}, enabled: false, liveConfirmed: false });
  assert.equal(payload.execution_policy?.max_cancel_replace, 1);
  const lsUs = normalizeWatchBotExecutionForm(values, { slicing: true, cancel: false, venue_candidates: [] });
  assert.equal(lsUs.limitTimeoutSeconds, 0);
  assert.equal(lsUs.maxCancelReplace, 0);
});
