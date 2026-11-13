import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import { checkWebSession, getWebSessionView, startWebSession, subscribeWebSession } from "./web-session";

// Separate file: needs window/document/BroadcastChannel stubs (read only when the
// session watch starts) and a fresh module session.
type Listener = (event: { persisted?: boolean; data?: unknown }) => void;
const channels: Array<{ onmessage: Listener | null }> = [];
Object.assign(globalThis, {
  window: {
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
    location: { reload: () => undefined, pathname: "/trading", search: "" },
  },
  document: { visibilityState: "visible", addEventListener: () => undefined, removeEventListener: () => undefined },
  BroadcastChannel: class { onmessage: Listener | null = null; constructor() { channels.push(this); } close() {} postMessage() {} },
});

test("AUTH-04-F1 R1 다른 탭 로그아웃 알림 전에 시작한 status 응답으로 화면을 정하지 않는다", async (t) => {
  const originalFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = originalFetch; });
  let serverAuthenticated = true;
  let calls = 0;
  let gate: Promise<void> | null = null;
  globalThis.fetch = async () => {
    calls += 1;
    const snapshot = serverAuthenticated;
    if (gate) await gate;
    return Response.json({ configured: true, authenticated: snapshot, expires_at: "2099-01-01T00:00:00Z" });
  };
  const stop = startWebSession();
  t.after(stop);
  await checkWebSession();
  assert.equal(getWebSessionView().state, "authenticated");

  let release!: () => void;
  gate = new Promise<void>((resolve) => { release = resolve; });
  const before = calls;
  const stale = checkWebSession(); // answers "authenticated" from before the revocation
  serverAuthenticated = false;
  const seen: string[] = [];
  const unsubscribe = subscribeWebSession(() => seen.push(getWebSessionView().state));
  // Another tab logged out. Only a check started after this event may decide the screen.
  channels[0]!.onmessage!({ data: { type: "logout" } });
  release();
  await stale;
  for (let i = 0; i < 50 && getWebSessionView().state !== "ended"; i += 1) await new Promise((resolve) => setImmediate(resolve));
  unsubscribe();
  assert.ok(!seen.includes("authenticated"), seen.join(","));
  assert.deepEqual(getWebSessionView(), { state: "ended", reason: "logout" });
  // The stale answer plus exactly one fresh check after both events.
  assert.equal(calls - before, 2);
});
