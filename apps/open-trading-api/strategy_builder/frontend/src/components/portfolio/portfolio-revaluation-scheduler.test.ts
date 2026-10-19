import assert from "node:assert/strict";
import test from "node:test";

import { PortfolioRevaluationScheduler, portfolioRevaluationIdentity } from "./portfolio-revaluation-scheduler";

type PendingTimer = { callback: () => void; at: number; cancelled: boolean };

function fixture() {
  let now = 1_000;
  const timers: PendingTimer[] = [];
  const scheduler = new PortfolioRevaluationScheduler<string>(
    () => now,
    (callback, delay) => {
      const timer = { callback, at: now + delay, cancelled: false };
      timers.push(timer);
      return timer as unknown as ReturnType<typeof setTimeout>;
    },
    (handle) => { (handle as unknown as PendingTimer).cancelled = true; },
  );
  const flush = async (target = now) => {
    now = target;
    for (;;) {
      const timer = timers.find((item) => !item.cancelled && item.at <= now);
      if (!timer) break;
      timer.cancelled = true;
      timer.callback();
      await Promise.resolve();
    }
    await Promise.resolve();
  };
  const fireOne = async (target: number) => {
    now = target;
    const timer = timers.find((item) => !item.cancelled && item.at <= now);
    if (!timer) return false;
    timer.cancelled = true;
    timer.callback();
    await Promise.resolve();
    return true;
  };
  return { scheduler, flush, fireOne, setNow: (value: number) => { now = value; }, now: () => now };
}

test("N14 I unchanged input makes no request before exact expiry and exactly one at representable expiry", async () => {
  const clock = fixture();
  let calls = 0;
  const execute = async () => {
    calls += 1;
    return {
      value: `v${calls}`,
      identity: `server-${calls}`,
      nextRevaluationAt: calls === 1 ? "1970-01-01T00:00:02.000000001Z" : null,
    };
  };
  clock.scheduler.configure("input-a", execute, () => {}, () => {});
  await clock.flush();
  assert.equal(calls, 1);
  clock.scheduler.configure("input-a", execute, () => {}, () => {});
  await clock.flush(2_000);
  assert.equal(calls, 1);
  await clock.flush(2_001);
  assert.equal(calls, 2);
});

test("N14 I identity change aborts the old request and drops its late response", async () => {
  const clock = fixture();
  const accepted: string[] = [];
  let resolveOld!: (value: { value: string; identity: string; nextRevaluationAt: null }) => void;
  let oldSignal: AbortSignal | null = null;
  clock.scheduler.configure("old", (signal) => {
    oldSignal = signal;
    return new Promise((resolve) => { resolveOld = resolve; });
  }, (value) => accepted.push(value), () => {});
  await clock.flush();
  clock.scheduler.configure("new", async () => ({ value: "new", identity: "new-server", nextRevaluationAt: null }), (value) => accepted.push(value), () => {});
  assert.ok(oldSignal);
  assert.equal((oldSignal as AbortSignal).aborted, true);
  resolveOld({ value: "old", identity: "old-server", nextRevaluationAt: null });
  await clock.flush();
  assert.deepEqual(accepted, ["new"]);
});

test("N14 I same identity keeps the accepted batch and does not execute again", async () => {
  const clock = fixture();
  const accepted: string[] = [];
  let calls = 0;
  const execute = async () => ({ value: `v${++calls}`, identity: "server", nextRevaluationAt: new Date(10_000).toISOString() });
  assert.equal(clock.scheduler.configure("same", execute, (value) => accepted.push(value), () => {}), true);
  await clock.flush();
  assert.deepEqual(accepted, ["v1"]);
  assert.equal(clock.scheduler.configure("same", execute, (value) => accepted.push(value), () => {}), false);
  await clock.flush(9_999);
  assert.deepEqual(accepted, ["v1"]);
  assert.equal(calls, 1);
});

test("N14 I tax toggle and pricing change notification independently change the request identity", () => {
  const base = {
    request: { valuation_basis: "display", axis_states: [{ market: "kr", axis: "UN", state: "closed" }] },
    holdingGeneration: "holding-a",
    valuationGeneration: "valuation-a",
    pricingChangeSequence: 0,
    afterCostEnabled: false,
    quoteRevision: [],
  };
  const initial = portfolioRevaluationIdentity(base);
  assert.notEqual(portfolioRevaluationIdentity({ ...base, afterCostEnabled: true }), initial);
  assert.notEqual(portfolioRevaluationIdentity({ ...base, pricingChangeSequence: 1 }), initial);
});

test("N14 I batch aggregate revision is transport state, not a scheduler wake-up", () => {
  const input = {
    request: { valuation_basis: "display", pricing_revision_seen: "batch-aggregate-1" },
    holdingGeneration: "holding-a",
    valuationGeneration: "valuation-a",
    pricingChangeSequence: 1,
    afterCostEnabled: false,
    quoteRevision: [],
  };
  assert.equal(
    portfolioRevaluationIdentity(input),
    portfolioRevaluationIdentity({ ...input, request: { ...input.request, pricing_revision_seen: "batch-aggregate-2" } }),
  );
});

test("N14 I response expired in flight is accepted then immediately reselected once", async () => {
  const clock = fixture();
  const accepted: string[] = [];
  let resolveFirst!: (value: { value: string; identity: string; nextRevaluationAt: string }) => void;
  let calls = 0;
  clock.scheduler.configure("input", async () => {
    calls += 1;
    if (calls === 1) return new Promise((resolve) => { resolveFirst = resolve; });
    return { value: "fresh", identity: "fresh", nextRevaluationAt: new Date(5_000).toISOString() };
  }, (value) => accepted.push(value), () => {});
  await clock.flush();
  clock.setNow(2_000);
  resolveFirst({ value: "expired", identity: "expired", nextRevaluationAt: new Date(1_500).toISOString() });
  await Promise.resolve();
  await Promise.resolve();
  await clock.flush();
  assert.equal(calls, 2);
  assert.deepEqual(accepted, ["expired", "fresh"]);
});

test("N14 I simultaneous expiry and input update coalesce without duplicate execution", async () => {
  const clock = fixture();
  const calls: string[] = [];
  const execute = (label: string) => async () => {
    calls.push(label);
    return { value: label, identity: label, nextRevaluationAt: label === "a" ? new Date(2_000).toISOString() : null };
  };
  clock.scheduler.configure("a", execute("a"), () => {}, () => {});
  await clock.flush();
  clock.setNow(2_000);
  clock.scheduler.configure("b", execute("b"), () => {}, () => {});
  await clock.flush();
  assert.deepEqual(calls, ["a", "b"]);
  assert.equal(clock.now(), 2_000);
});

test("N14 I expiry callback queued before input update is cancelled by the new identity", async () => {
  const clock = fixture();
  const calls: string[] = [];
  const execute = (label: string) => async () => {
    calls.push(label);
    return { value: label, identity: label, nextRevaluationAt: label === "a" ? new Date(2_000).toISOString() : null };
  };
  clock.scheduler.configure("a", execute("a"), () => {}, () => {});
  await clock.flush();
  assert.equal(await clock.fireOne(2_000), true);
  clock.scheduler.configure("b", execute("b"), () => {}, () => {});
  await clock.flush();
  assert.deepEqual(calls, ["a", "b"]);
});

test("COST-FIX failure is reported, manual retry succeeds, and cancelled failure is ignored", async () => {
  const clock = fixture();
  const errors: unknown[] = [];
  const failed = (cause: unknown) => { errors.push(cause); };
  const accepted: string[] = [];
  const busy: boolean[] = [];
  const failure = new Error("synthetic 503");
  clock.scheduler.configure("on", async () => { throw failure; }, value => accepted.push(value), value => busy.push(value), failed);
  await clock.flush();
  assert.deepEqual(errors, [failure]);
  assert.equal(busy.at(-1), false);
  clock.scheduler.configure("retry-1", async () => ({value: "fresh", identity: "server", nextRevaluationAt: null}), value => accepted.push(value), value => busy.push(value), failed);
  await clock.flush();
  assert.deepEqual(accepted, ["fresh"]);
  let rejectOld!: (cause: unknown) => void;
  clock.scheduler.configure("pending", () => new Promise((_, reject) => { rejectOld = reject; }), () => {}, () => {}, failed);
  await clock.flush();
  clock.scheduler.configure("off", async () => ({value: "off", identity: "off", nextRevaluationAt: null}), value => accepted.push(value), () => {}, failed);
  rejectOld(new Error("old failure"));
  await clock.flush();
  assert.deepEqual(errors, [failure]);
  assert.deepEqual(accepted, ["fresh", "off"]);
  clock.scheduler.dispose();
});
