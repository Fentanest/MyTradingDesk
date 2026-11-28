import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { krAfterProtocolSnapshot, krAfterProtocolSubscribe, krEnsureAfterProtocol, krNoteAfterOrigin, resetKrAfterProtocolForTest, type KrAfterDecision } from "./kr-after-protocol";

// The one protocol-check executor (DESIGN-G4UI-ORDERING v2.2 §4.1, AC1~AC4, AC6, K1~K5).
const A = "a".repeat(32), B = "b".repeat(32), C = "c".repeat(32);

type Call = { init: RequestInit; resolve: (r: Response) => void; reject: (e: unknown) => void };
function harness() {
  const calls: Call[] = [];
  let timers: { at: number; fn: () => void; id: number }[] = [];
  let now = 0, next = 0;
  resetKrAfterProtocolForTest({
    fetch: (_url, init) => new Promise<Response>((resolve, reject) => calls.push({ init, resolve, reject })),
    url: path => `http://127.0.0.1:1${path}`,
    setTimeout: (fn, ms) => { const id = ++next; timers.push({ at: now + ms, fn, id }); return id; },
    clearTimeout: id => { timers = timers.filter(t => t.id !== id); },
  });
  const decisions: KrAfterDecision[] = [];
  krAfterProtocolSubscribe(() => decisions.push(krAfterProtocolSnapshot()));
  const settle = () => new Promise<void>(resolve => setImmediate(resolve));
  return {
    calls, decisions,
    async answer(i: number, body: unknown, status = 200) { calls[i].resolve(new Response(typeof body === "string" ? body : JSON.stringify(body), { status })); await settle(); await settle(); },
    async advance(ms: number) { now += ms; for (const t of timers.filter(t => t.at <= now)) { timers = timers.filter(x => x !== t); t.fn(); } await settle(); },
    view: () => krAfterProtocolSnapshot(),
  };
}
const yes = (boot: string) => ({ protocol: 2, boot_id: boot });

// AC1: never cached; only a valid protocol-2 answer with a boot id is "supported"; 404 of this
// endpoint and protocol 0 are "unsupported"; everything else is a failed check (no change).
test("AC1: check answers are classified; failures never pose as supported or unsupported", async () => {
  const h = harness();
  krEnsureAfterProtocol();
  assert.equal(h.calls[0].init.cache, "no-store");
  await h.answer(0, { protocol: 2 }); // no boot id
  assert.equal(h.view().kind, "unknown");
  await h.advance(60_000); await h.answer(1, "not json");
  assert.equal(h.view().kind, "unknown");
  await h.advance(60_000); await h.answer(2, {}, 500);
  assert.equal(h.view().kind, "unknown");
  await h.advance(60_000); await h.answer(3, yes(A));
  assert.deepEqual(h.view(), { kind: "supported", boot: A });
  krNoteAfterOrigin(null); await h.answer(4, {}, 404);
  assert.deepEqual(h.view(), { kind: "unsupported" });
  krNoteAfterOrigin(B); await h.answer(5, { protocol: 0 });
  assert.deepEqual(h.view(), { kind: "unsupported" });
});

// AC2: a check that timed out has no right to apply; its late result is ignored.
test("AC2: a timed-out check's late answer is ignored", async () => {
  const h = harness();
  krEnsureAfterProtocol();
  await h.advance(10_000); // P1 times out (failed) -> retry in 60s
  await h.advance(60_000); // P2
  await h.answer(1, yes(B));
  await h.answer(0, yes(A)); // late P1
  assert.deepEqual(h.view(), { kind: "supported", boot: B });
  assert.deepEqual(h.decisions, [{ kind: "supported", boot: B }]);
});

// AC3: evidence that arrives while a check runs and disagrees with its result means that
// result is not shown; one follow-up check decides. Trace [A, A, C], never "unsupported".
test("AC3: a result needing a follow-up check is not shown in between", async () => {
  const h = harness();
  krEnsureAfterProtocol(); await h.answer(0, yes(A));
  krNoteAfterOrigin(null);          // P1 starts (anonymous evidence)
  krNoteAfterOrigin(C); krNoteAfterOrigin(C); // current boot's data arrives twice: merged
  await h.answer(1, { protocol: 0 }); // P1 answered by a transient protocol-off boot
  assert.deepEqual(h.view(), { kind: "supported", boot: A });
  assert.equal(h.calls.length, 3); // exactly one follow-up
  await h.answer(2, yes(C));
  assert.deepEqual(h.decisions, [{ kind: "supported", boot: A }, { kind: "supported", boot: C }]);
});

// AC4: starting a check or a failed check changes nothing on screen; the retry really runs.
test("AC4: check start and failure keep the decision; the retry runs again", async () => {
  const h = harness();
  krEnsureAfterProtocol(); await h.answer(0, yes(A));
  krNoteAfterOrigin(B);
  assert.deepEqual(h.view(), { kind: "supported", boot: A });
  h.calls[1].reject(new Error("network")); await new Promise(r => setImmediate(r));
  assert.deepEqual(h.view(), { kind: "supported", boot: A });
  await h.advance(60_000);
  assert.equal(h.calls.length, 3);
  await h.answer(2, yes(B));
  assert.deepEqual(h.view(), { kind: "supported", boot: B });
});

// K1: new boot G2 confirmed, then an old boot's anonymous answer arrives late: it only prompts
// a check, which confirms G2 again — no change, no notice.
test("K1/K2/K3/K4: data answers only prompt checks; the check decides", async () => {
  const h = harness();
  krEnsureAfterProtocol(); await h.answer(0, { protocol: 0 }); // old boot, protocol off
  assert.deepEqual(h.view(), { kind: "unsupported" });
  krNoteAfterOrigin(null); assert.equal(h.calls.length, 1); // agrees with "unsupported": no check
  krNoteAfterOrigin(B); await h.answer(1, yes(B));             // K2/K4: recovered boot
  assert.deepEqual(h.view(), { kind: "supported", boot: B });
  krNoteAfterOrigin(B); assert.equal(h.calls.length, 2);       // AC6: agreeing meta is no reason
  krNoteAfterOrigin(null); await h.answer(2, yes(B));          // K1: late anonymous answer
  assert.deepEqual(h.view(), { kind: "supported", boot: B });
  krNoteAfterOrigin(null); await h.answer(3, {}, 404);         // K3: real rollback
  assert.deepEqual(h.view(), { kind: "unsupported" });
  assert.deepEqual(h.decisions, [{ kind: "unsupported" }, { kind: "supported", boot: B }, { kind: "unsupported" }]);
});

// No after view open: data answers prompt no check (other views send no extra request).
// Opening an after view checks once afresh while the last decision stays on screen.
test("checks run only while an after view is open; opening one checks afresh", async () => {
  const h = harness();
  krNoteAfterOrigin(null); krNoteAfterOrigin(B);
  assert.equal(h.calls.length, 0);
  const close = krEnsureAfterProtocol(); await h.answer(0, yes(A));
  close();
  krNoteAfterOrigin(B);
  assert.equal(h.calls.length, 1);
  krEnsureAfterProtocol();
  assert.equal(h.calls.length, 2);
  assert.deepEqual(h.view(), { kind: "supported", boot: A }); // unchanged while it runs
});

// The last after view closes while a check runs: the check, its timer and the retry end; its late
// failure starts nothing (Astra 60f80b65 counterexample, closed view / other tab).
test("closing the last after view ends the running check; its late failure retries nothing", async () => {
  const h = harness();
  const close = krEnsureAfterProtocol();
  close();
  assert.equal(h.calls[0].init.signal?.aborted, true);
  await h.answer(0, {}, 500); await h.advance(60_000); await h.advance(60_000);
  assert.equal(h.calls.length, 1);
});

// Close and reopen while a check runs: reopening checks afresh at once, the pre-close check's late
// "protocol 0" changes nothing, so the screen never shows the unsupported mode in between.
test("reopening starts a fresh check; the pre-close check's late answer is ignored", async () => {
  const h = harness();
  const close = krEnsureAfterProtocol(); await h.answer(0, yes(A));
  krNoteAfterOrigin(null); // P1 runs
  close(); krEnsureAfterProtocol();
  assert.equal(h.calls.length, 3); // P2 started at once
  await h.answer(1, { protocol: 0 }); // late P1
  assert.deepEqual(h.view(), { kind: "supported", boot: A });
  await h.answer(2, yes(B));
  assert.deepEqual(h.decisions, [{ kind: "supported", boot: A }, { kind: "supported", boot: B }]);
});

// Two after views share one executor: closing one leaves the other's checks working.
test("closing one of two after views keeps checking for the other", async () => {
  const h = harness();
  const a = krEnsureAfterProtocol(), b = krEnsureAfterProtocol();
  assert.equal(h.calls.length, 1);
  a(); await h.answer(0, yes(A));
  krNoteAfterOrigin(B); await h.answer(1, yes(B));
  assert.deepEqual(h.view(), { kind: "supported", boot: B });
  b(); krNoteAfterOrigin(null);
  assert.equal(h.calls.length, 2);
});

// AC2: a timed-out P1 answering while P2 is still pending cannot apply.
test("AC2: a timed-out check answering while the next one runs is ignored", async () => {
  const h = harness();
  krEnsureAfterProtocol();
  await h.advance(10_000); await h.advance(60_000);
  await h.answer(0, yes(A));
  assert.equal(h.view().kind, "unknown");
  await h.answer(1, yes(B));
  assert.deepEqual(h.view(), { kind: "supported", boot: B });
});
