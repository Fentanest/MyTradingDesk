import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

import { apiGet, apiPost } from "./client";
import {
  checkWebSession,
  getWebSessionView,
  logoutWebSession,
  reportWebSessionSuspect,
  settleWebSessionMutations,
  startWebSession,
} from "./web-session";
import { SessionProvider } from "../../components/session/SessionProvider";

const tick = () => new Promise<void>((resolve) => setImmediate(resolve));
async function until(condition: () => boolean): Promise<void> {
  for (let i = 0; i < 50 && !condition(); i += 1) await tick();
  assert.ok(condition());
}
function deferred() {
  let release!: () => void;
  const promise = new Promise<void>((resolve) => { release = resolve; });
  return { promise, release };
}

// AUTH-04: one module-level session, so the scenario runs in order.
test("AUTH-04 세션 확인·거절 구분·늦은 응답·로그아웃 경쟁", async (t) => {
  const originalFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = originalFetch; });
  let statusCalls = 0;
  let authenticated = true;
  let statusGate: Promise<void> | null = null;
  const late = deferred();
  const write = deferred();
  const logoutHeaders: Headers[] = [];
  globalThis.fetch = async (input, init) => {
    const url = String(input);
    if (url === "/auth/status") {
      statusCalls += 1;
      const answer = authenticated;
      if (statusGate) await statusGate;
      return Response.json(answer
        ? { configured: true, authenticated: true, expires_at: "2099-01-01T00:00:00Z" }
        : { configured: true, authenticated: false });
    }
    if (url === "/auth/logout") {
      logoutHeaders.push(new Headers(init?.headers));
      return new Response(null, { status: 204 });
    }
    if (url.endsWith("/api/broker")) return Response.json({ code: "unauthorized", message: "증권사 인증 실패", details: null }, { status: 401 });
    if (url.endsWith("/api/expired")) return Response.json({ code: "session_required", message: "인증 필요", details: null }, { status: 401 });
    if (url.endsWith("/api/late")) { await late.promise; return Response.json({ rows: ["old"] }); }
    if (url.endsWith("/api/write")) { await write.promise; return Response.json({ accepted: true }); }
    throw new Error(`unexpected ${url}`);
  };

  const stop = startWebSession();
  t.after(stop);
  await checkWebSession();
  assert.equal(getWebSessionView().state, "authenticated");

  // Broker 401 is not a WTS session rejection: no status check.
  await assert.rejects(apiGet("/api/broker"), (error: { statusCode?: number }) => error.statusCode === 401);
  assert.equal(statusCalls, 1);
  // Stream closes from several sockets collapse into one status request.
  reportWebSessionSuspect();
  reportWebSessionSuspect();
  await until(() => statusCalls === 2);
  await tick();
  assert.equal(statusCalls, 2);

  // A read started in this session, then a WTS session_required -> status says ended.
  const lateRead = apiGet("/api/late");
  authenticated = false;
  await assert.rejects(apiGet("/api/expired"), (error: { statusCode?: number }) => error.statusCode === 401);
  await until(() => getWebSessionView().state === "ended");
  assert.deepEqual(getWebSessionView(), { state: "ended", reason: "expired" });
  // The old read arrives afterwards and is dropped instead of reaching screens/caches.
  late.release();
  await assert.rejects(lateRead, { name: "AbortError" });

  // Re-login elsewhere (no window here, so no reload) -> authenticated again.
  authenticated = true;
  await checkWebSession();
  assert.equal(getWebSessionView().state, "authenticated");

  // Logout while a status answer (authenticated) and a write are in flight.
  const gate = deferred();
  statusGate = gate.promise;
  const staleCheck = checkWebSession();
  const pendingWrite = apiPost<{ accepted: boolean }>("/api/write", { order: "stub" });
  assert.equal(await logoutWebSession(false), true);
  assert.equal(logoutHeaders[0]?.get("x-wts-request"), "1");
  gate.release();
  await staleCheck;
  assert.deepEqual(getWebSessionView(), { state: "ended", reason: "logout" });
  // The write is not aborted or discarded: its result still reaches the caller.
  let settled = false;
  const settling = settleWebSessionMutations(5_000).then(() => { settled = true; });
  await tick();
  assert.equal(settled, false);
  write.release();
  assert.deepEqual(await pendingWrite, { accepted: true });
  await settling;
});

test("AUTH-04 초기 판정 전에는 데이터 화면을 그리지 않는다", () => {
  const html = renderToStaticMarkup(createElement(SessionProvider, null, createElement("p", null, "계좌 데이터")));
  assert.match(html, /세션 확인 중/);
  assert.doesNotMatch(html, /계좌 데이터/);
});
