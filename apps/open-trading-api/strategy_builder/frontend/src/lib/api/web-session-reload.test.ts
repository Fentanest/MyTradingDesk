import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import { apiPost } from "./client";
import { checkWebSession, endWebSession, settleWebSessionMutations } from "./web-session";
import { lockOrderResult, readOrderResultLock } from "../../components/markets/shared/desk/order-result-lock";

// Separate file: a window stub with a reload counter and a fresh module session.
// Reviewer reproduction (AUTH-04-F1 R2 remainder) kept with the normal expectation.
test("AUTH-04-F2 다른 탭 재로그인 감지 새로고침은 변경 결과와 미확정 기록 뒤에만 한다", async (t) => {
  const originalFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = originalFetch; });
  const saved = new Map<string, string>();
  const key = "desk-order-result:f2-synthetic";
  let reloads = 0;
  let lockAtReload = -1;
  Object.assign(globalThis, {
    window: {
      localStorage: { getItem: () => null },
      sessionStorage: {
        getItem: (k: string) => saved.get(k) ?? null,
        setItem: (k: string, v: string) => saved.set(k, v),
        removeItem: (k: string) => saved.delete(k),
      },
      location: { reload: () => { reloads += 1; lockAtReload = readOrderResultLock(key); } },
    },
  });
  let release!: () => void;
  const gate = new Promise<void>((resolve) => { release = resolve; });
  let bodyRead = false;
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    if (String(input) === "/auth/status") return Response.json({ configured: true, authenticated: true });
    return {
      ok: true, status: 200, headers: new Headers({ "content-type": "application/json" }),
      json: async () => { bodyRead = true; await gate; throw new TypeError("synthetic response truncated"); },
    } as unknown as Response;
  }) as typeof fetch;

  await checkWebSession();
  const write = apiPost("/api/order-stub", {}).catch(() => { lockOrderResult(key); });
  while (!bodyRead) await new Promise((resolve) => setImmediate(resolve));
  endWebSession("logout");
  const waiting = settleWebSessionMutations();
  await checkWebSession(); // focus / BroadcastChannel sees the other tab's new login
  await new Promise((resolve) => setTimeout(resolve, 20));
  assert.equal(reloads, 0, "no reload before the result body and the uncertain-result lock");
  release();
  await write;
  await waiting;
  for (let i = 0; i < 50 && reloads === 0; i += 1) await new Promise((resolve) => setTimeout(resolve, 0));
  assert.equal(reloads, 1);
  assert.ok(lockAtReload > 0, "the uncertain-result lock exists before the document leaves");
});
