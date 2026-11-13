import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import { PortfolioRevaluationScheduler, portfolioRevaluationIdentity, portfolioProjectionScope } from "./portfolio-revaluation-scheduler";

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
    // Drain a completed flight before selecting the zero-delay follow-up timer.
    await Promise.resolve();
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

test("PROJECTION-FIX two identity changes retain one flight then run only the latest", async () => {
  const clock = fixture();
  const accepted: string[] = [];
  let resolveOld!: (value: { value: string; identity: string; nextRevaluationAt: null }) => void;
  let oldSignal: AbortSignal | null = null;
  let calls = 0;
  clock.scheduler.configure("old", (signal) => {
    calls += 1;
    oldSignal = signal;
    return new Promise((resolve) => { resolveOld = resolve; });
  }, (value) => accepted.push(value), () => {});
  await clock.flush();
  clock.scheduler.configure("intermediate", async () => { calls += 1; throw new Error("must coalesce"); }, () => {}, () => {});
  clock.scheduler.configure("new", async () => { calls += 1; return { value: "new", identity: "new-server", nextRevaluationAt: null }; }, (value) => accepted.push(value), () => {});
  assert.ok(oldSignal);
  assert.equal((oldSignal as AbortSignal).aborted, false);
  await clock.flush();
  assert.equal(calls, 1);
  resolveOld({ value: "old", identity: "old-server", nextRevaluationAt: null });
  await clock.flush();
  assert.deepEqual(accepted, ["new"]);
  assert.equal(calls, 2);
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


test("PROJECTION-FIX one-second quotes while cost is on cannot starve the first response", async () => {
  const clock = fixture();
  let complete!: (value: {value: string; identity: string; nextRevaluationAt: null}) => void;
  let calls = 0;
  const accepted: string[] = [];
  const busy: boolean[] = [];
  const execute = () => { calls++; return new Promise<{value: string; identity: string; nextRevaluationAt: null}>(resolve => { complete = resolve; }); };
  for (let tick = 0; tick < 25; tick++) {
    clock.scheduler.configure(portfolioRevaluationIdentity({
      request: { valuation_basis: "display", axis_states: [{ market: "us", axis: "regular", state: "open" }] },
      holdingGeneration: "h1", valuationGeneration: "v1", pricingChangeSequence: 0, afterCostEnabled: true,
      quoteRevision: [{price: 100 + tick, quotedAt: new Date(tick * 1000).toISOString()}],
    }), execute, value => accepted.push(value), value => busy.push(value));
    await clock.flush(1000 + tick * 1000);
  }
  assert.equal(calls, 1);
  complete({value: "first batch", identity: "server", nextRevaluationAt: null});
  await clock.flush();
  assert.deepEqual(accepted, ["first batch"]);
  assert.equal(busy.at(-1), false);
  clock.scheduler.dispose();
});

test("PROJECTION-FIX toggle bursts keep the accepted value, coalesce, and off refreshes slowly", async () => {
  const clock = fixture();
  let calls = 0;
  let complete!: (value: {value: string; identity: string; nextRevaluationAt: null}) => void;
  const accepted: string[] = [];
  const accept = (value: string) => accepted.push(value);
  const result = (value: string) => ({ value, identity: value, nextRevaluationAt: null });
  clock.scheduler.configure("off", async () => { calls++; return result("previous"); }, accept, () => {}, undefined, 120_000);
  await clock.flush();
  await clock.flush(120_999);
  assert.equal(calls, 1);
  await clock.flush(121_000);
  assert.equal(calls, 2);
  clock.scheduler.configure("on", () => { calls++; return new Promise(resolve => { complete = resolve; }); }, accept, () => {});
  await clock.flush();
  clock.scheduler.configure("off", async () => { throw new Error("intermediate toggle"); }, accept, () => {});
  clock.scheduler.configure("on", async () => { calls++; return result("latest"); }, accept, () => {});
  await clock.flush();
  assert.deepEqual(accepted, ["previous", "previous"]);
  assert.equal(calls, 3);
  complete(result("superseded"));
  await clock.flush();
  assert.equal(calls, 4);
  assert.equal(accepted.at(-1), "latest");
  clock.scheduler.dispose();
});

test("PROJECTION-FIX cancellation releases busy and rejects late results", async () => {
  const clock = fixture();
  const busy: boolean[] = [];
  const accepted: string[] = [];
  let reject!: (cause: Error) => void;
  clock.scheduler.configure("on", signal => new Promise((_, fail) => {
    reject = fail;
    signal.addEventListener("abort", () => fail(new Error("cancelled")));
  }), value => accepted.push(value), value => busy.push(value));
  await clock.flush();
  clock.scheduler.dispose();
  await clock.flush();
  assert.equal(busy.at(-1), false);
  assert.deepEqual(accepted, []);
  const errors: unknown[] = [];
  clock.scheduler.configure("retry", () => new Promise((_, fail) => { reject = fail; }), () => {}, value => busy.push(value), cause => errors.push(cause));
  await clock.flush();
  reject(new DOMException("request cancelled", "AbortError"));
  await clock.flush();
  assert.equal(busy.at(-1), false);
  assert.equal((errors[0] as Error).message, "request cancelled");
  clock.scheduler.dispose();
});


test("PROJECTION-FIX-F1 failed refresh retries at the on/off interval and recovery honors server expiry", async () => {
  for (const interval of [30_000, 120_000]) {
    const clock = fixture();
    let calls = 0;
    const accepted: string[] = [];
    const errors: unknown[] = [];
    const busy: boolean[] = [];
    clock.scheduler.configure("same", async () => {
      calls++;
      if (calls <= 2) throw new Error("temporary 503");
      return { value: "recovered", identity: "server", nextRevaluationAt: new Date(clock.now() + 5000).toISOString() };
    }, value => accepted.push(value), value => busy.push(value), error => errors.push(error), interval);
    await clock.flush();
    assert.equal(busy.at(-1), false);
    await clock.flush(1000 + interval - 1);
    assert.equal(calls, 1);
    await clock.flush(1000 + interval);
    assert.equal(calls, 2);
    await clock.flush(1000 + 2 * interval - 1);
    assert.equal(calls, 2);
    await clock.flush(1000 + 2 * interval);
    assert.equal(calls, 3);
    assert.equal(errors.length, 2);
    assert.deepEqual(accepted, ["recovered"]);
    await clock.flush(1000 + 2 * interval + 4999);
    assert.equal(calls, 3);
    await clock.flush(1000 + 2 * interval + 5000);
    assert.equal(calls, 4);
    clock.scheduler.dispose();
    await clock.flush(clock.now() + interval);
    assert.equal(calls, 4);
  }
});

test("PROJECTION-FIX-F1 KR-only result scope stays valid through an irrelevant US session change", async () => {
  const clock = fixture();
  let calls = 0;
  let accepted: { value: string; scope: string } | null = null;
  const krRequest = { holding_generation: "h1", venue_axis: "J", axis_states: [{ market: "kr", axis: "J", state: "closed" }] };
  for (const usSession of ["regular", "after"]) {
    // The KR-only request has no US axis, exactly as the panel's request identity.
    const request = krRequest;
    const scope = portfolioProjectionScope(request);
    const identity = portfolioRevaluationIdentity({ request, holdingGeneration: "h1", valuationGeneration: "v1", pricingChangeSequence: 0, afterCostEnabled: false });
    clock.scheduler.configure(identity, async () => { calls++; return { value: "KR result", identity: "server", nextRevaluationAt: null }; }, value => { accepted = { value, scope }; }, () => {});
    await clock.flush();
    assert.equal(calls, 1);
    assert.equal((accepted as {value: string; scope: string} | null)?.scope, scope);
    assert.equal((accepted as {value: string; scope: string} | null)?.value, "KR result");
    const mixed = { ...request, axis_states: [...request.axis_states, { market: "us", axis: usSession, state: "closed" }] };
    assert.notEqual(portfolioProjectionScope(mixed), scope);
  }
  const mixed = { ...krRequest, axis_states: [{ market: "us", axis: "regular" }] };
  assert.notEqual(portfolioProjectionScope(mixed), portfolioProjectionScope({ ...mixed, axis_states: [{ market: "us", axis: "after" }] }));
  clock.scheduler.dispose();
});
