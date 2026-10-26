import assert from "node:assert/strict";
import test from "node:test";

import { getWebSessionView, startWebSession } from "./web-session";

test("W-SESSION-LRU checks before cookie expiry and accepts the server's extended deadline", async (t) => {
  let now = Date.parse("2026-10-26T00:00:00Z");
  const ttl = 24 * 60 * 60 * 1_000;
  let expiry = now + ttl;
  let authenticated = true;
  let callback: (() => void) | undefined;
  let delay = 0;
  let calls = 0;
  t.mock.method(Date, "now", () => now);
  t.mock.method(globalThis, "setTimeout", (fn: () => void, ms: number) => {
    callback = () => { callback = undefined; fn(); };
    delay = ms;
    return 1 as unknown as ReturnType<typeof setTimeout>;
  });
  t.mock.method(globalThis, "clearTimeout", () => { callback = undefined; });
  t.mock.method(globalThis, "fetch", async () => {
    calls += 1;
    return Response.json({ configured: true, authenticated, expires_at: new Date(expiry).toISOString() });
  });
  Object.assign(globalThis, {
    window: { addEventListener() {}, removeEventListener() {} },
    document: { addEventListener() {}, removeEventListener() {} },
    BroadcastChannel: class { close() {} },
  });
  const stop = startWebSession();
  t.after(stop);
  const settle = () => new Promise<void>((resolve) => setImmediate(resolve));
  await settle();
  assert.equal(calls, 1);
  assert.equal(delay, ttl / 2);
  assert.ok(callback);

  // Only the open stream has kept the server session alive. This HTTP check
  // can receive Set-Cookie before the original browser cookie disappears.
  now += delay;
  expiry = now + ttl;
  callback();
  await settle();
  assert.equal(calls, 2);
  assert.deepEqual(getWebSessionView(), { state: "authenticated", expiresAt: expiry });
  assert.equal(delay, ttl / 2);

  authenticated = false; // evicted sessions are still decided by server status
  callback!();
  await settle();
  assert.deepEqual(getWebSessionView(), { state: "ended", reason: "expired" });
  assert.equal(callback, undefined);
});
