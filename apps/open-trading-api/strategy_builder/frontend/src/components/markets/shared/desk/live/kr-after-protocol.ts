/**
 * The one owner of "which gateway boot is current, and does it speak the after-hours display
 * protocol" (DESIGN-G4UI-ORDERING v2.2 §4.1, AC1~AC4). Only a completed, still-current check
 * of the dedicated endpoint changes the decision; data responses are only reasons to check.
 *
 *  - One check at a time. A check that timed out or was superseded loses its right to apply
 *    (round token), so its late completion is ignored (AC2).
 *  - Evidence that arrives while a check runs is merged; if the finished result does not
 *    match that evidence the result is not shown and one follow-up check decides (AC3).
 *  - Starting a check or a failed check never changes the decision; a failed check is retried
 *    (next reason or 60s later) and is not "unsupported" (AC4).
 *  - 404 of this endpoint and protocol 0 mean "unsupported"; anything else that is not a
 *    valid protocol-2 answer with a boot id is a failed check (AC1).
 */
import { buildApiUrl } from "@/lib/api/client";
import { createListenerHub } from "@/generated/frontend-shared/utils/listener-hub";
import { isKrBootId } from "./kr-daily-display";

export type KrAfterDecision = { kind: "unknown" } | { kind: "supported"; boot: string } | { kind: "unsupported" };
type Outcome = KrAfterDecision | { kind: "failed" };

const CHECK_PATH = "/api/markets/realtime/after-display/protocol";
const CHECK_TIMEOUT_MS = 10_000;
const RETRY_MS = 60_000;
const ANONYMOUS = "\u0000anonymous";

type Env = {
  fetch: (url: string, init: RequestInit) => Promise<Response>;
  url: (path: string) => string;
  setTimeout: (fn: () => void, ms: number) => unknown;
  clearTimeout: (handle: unknown) => void;
};

let env: Env | null = null;
let decision: KrAfterDecision = { kind: "unknown" };
let round = 0;
let running: { round: number; abort: AbortController; timer: unknown } | null = null;
let evidence = new Set<string>();
let retry: unknown = null;
let demand = 0; // open after views; with none, data answers prompt nothing (no needless checks)
const listeners = createListenerHub();

function defaultEnv(): Env {
  return {
    fetch: (url, init) => fetch(url, init),
    url: buildApiUrl,
    // In the browser the page owns the executor; in Node (tests, SSR) its check/retry timers
    // must not keep the process alive.
    setTimeout: (fn, ms) => { const handle = setTimeout(fn, ms); (handle as { unref?: () => void }).unref?.(); return handle; },
    clearTimeout: handle => clearTimeout(handle as ReturnType<typeof setTimeout>),
  };
}
const current = () => (env ??= defaultEnv());

/** Whether a piece of evidence (a boot id, or none) agrees with a decision. */
const agrees = (d: KrAfterDecision, key: string) =>
  (d.kind === "supported" && d.boot === key) || (d.kind === "unsupported" && key === ANONYMOUS);

async function check(abort: AbortController): Promise<Outcome> {
  try {
    const res = await current().fetch(current().url(CHECK_PATH), { cache: "no-store", headers: { "Cache-Control": "no-cache" }, signal: abort.signal });
    if (res.status === 404) return { kind: "unsupported" };
    if (!res.ok) return { kind: "failed" };
    const body: unknown = await res.json();
    const b = (body && typeof body === "object" ? body : {}) as Record<string, unknown>;
    if (b.protocol === 2 && isKrBootId(b.boot_id)) return { kind: "supported", boot: b.boot_id };
    if (b.protocol === 0 && b.boot_id === undefined) return { kind: "unsupported" };
    return { kind: "failed" };
  } catch {
    return { kind: "failed" };
  }
}

function start() {
  if (running) return;
  if (retry !== null) { current().clearTimeout(retry); retry = null; }
  const r = ++round;
  const abort = new AbortController();
  evidence = new Set();
  const timer = current().setTimeout(() => finish(r, { kind: "failed" }, true), CHECK_TIMEOUT_MS);
  running = { round: r, abort, timer };
  void check(abort).then(outcome => finish(r, outcome, false));
}

function finish(r: number, outcome: Outcome, timedOut: boolean) {
  if (!running || running.round !== r) return; // superseded or already ended: no right to apply
  current().clearTimeout(running.timer);
  if (timedOut) running.abort.abort();
  running = null;
  const pending = evidence;
  evidence = new Set();
  if (outcome.kind === "failed") {
    if (pending.size) start();
    else retry = current().setTimeout(() => { retry = null; start(); }, RETRY_MS);
    return;
  }
  if ([...pending].some(key => !agrees(outcome, key))) { start(); return; } // newer evidence disagrees
  if (decision.kind !== outcome.kind || (decision.kind === "supported" && outcome.kind === "supported" && decision.boot !== outcome.boot)) {
    decision = outcome;
    listeners.notify();
  }
}

/** A data response arrived: its top-level boot id (null when it carries no protocol). */
export function krNoteAfterOrigin(boot: string | null) {
  if (demand === 0) return;
  const key = boot ?? ANONYMOUS;
  if (running) { evidence.add(key); return; }
  if (!agrees(decision, key)) start();
}

/** The last after view closed: the running check, its timer, the retry and the evidence end.
 * The running check loses its right to apply (running = null; the round number is never
 * reused), so its late answer changes nothing and starts nothing. */
function stopAll() {
  if (running) { current().clearTimeout(running.timer); running.abort.abort(); running = null; }
  if (retry !== null) { current().clearTimeout(retry); retry = null; }
  evidence = new Set();
}

/** An after view opened. Opening the first one starts a fresh check; the last confirmed decision
 * stays on screen until that check (or a follow-up) is applied. Returns the release for closing. */
export function krEnsureAfterProtocol(): () => void {
  demand++;
  if (demand === 1) start();
  let released = false;
  return () => {
    if (released) return;
    released = true;
    if (--demand === 0) stopAll();
  };
}

export const krAfterProtocolSnapshot = () => decision;
export function krAfterProtocolSubscribe(listener: () => void) {
  return listeners.subscribe(listener);
}

/** Tests only: fresh executor with injected fetch/timers. */
export function resetKrAfterProtocolForTest(next: Partial<Env> | null) {
  if (running) { current().clearTimeout(running.timer); running.abort.abort(); }
  if (retry !== null) current().clearTimeout(retry);
  env = next ? { ...defaultEnv(), ...next } : null;
  decision = { kind: "unknown" }; round = 0; running = null; evidence = new Set(); retry = null; demand = 0;
  listeners.clear();
}
