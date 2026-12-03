import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

import { apiGet, apiPost } from "./client";
import {
  checkWebSession,
  endWebSession,
  getWebSessionLoginNavigation,
  getWebSessionView,
  isWebSessionUnsentAbort,
  leaveWebSessionWhileWaiting,
  logoutWebSession,
  registerWebSessionCache,
  reportWebSessionSuspect,
  settleWebSessionMutations,
  startWebSession,
  startWebSessionLoginNavigation,
} from "./web-session";
import { collectOfficialCalendarNow } from "./system-status";
import { lockOrderResult, readOrderResultLock } from "../../components/markets/shared/desk/order-result-lock";
import { loadUsWatchlist } from "../../components/markets/shared/desk/live/us";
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
    if (url.endsWith("/api/write")) {
      // Headers arrive at once; the body (an indeterminate order result) only on release.
      const stream = new ReadableStream<Uint8Array>({ start(controller) {
        void write.promise.then(() => {
          controller.enqueue(new TextEncoder().encode(JSON.stringify({ code: "result_indeterminate", message: "주문 결과 미확정", details: null })));
          controller.close();
        });
      } });
      return new Response(stream, { status: 504, headers: { "content-type": "application/json" } });
    }
    throw new Error(`unexpected ${url}`);
  };

  const stop = startWebSession();
  t.after(stop);
  await checkWebSession();
  assert.equal(getWebSessionView().state, "authenticated");

  // Broker 401 is not a WTS session rejection: no status check.
  await assert.rejects(apiGet("/api/broker"), (error: { statusCode?: number }) => error.statusCode === 401);
  assert.equal(statusCalls, 1);
  // A burst of stream closes costs one check plus at most one trailing check (F1-R1).
  reportWebSessionSuspect();
  reportWebSessionSuspect();
  reportWebSessionSuspect();
  await until(() => statusCalls === 3);
  await tick();
  assert.equal(statusCalls, 3);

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
  // F1-R2: the caller records the uncertain result in its own catch (like the order panel).
  let lockRecorded = false;
  const pendingWrite = apiPost<{ accepted: boolean }>("/api/write", { order: "stub" })
    .catch((error: { statusCode?: number }) => { lockRecorded = error.statusCode === 504; });
  assert.equal(await logoutWebSession(false), true);
  assert.equal(logoutHeaders[0]?.get("x-wts-request"), "1");
  gate.release();
  await staleCheck;
  assert.deepEqual(getWebSessionView(), { state: "ended", reason: "logout" });
  // F1-R2: logout navigation waits for the body and the caller's handling, with no time limit;
  // the sent write is neither aborted nor resent.
  let settled = false;
  const settling = settleWebSessionMutations().then(() => { settled = true; });
  await new Promise((resolve) => setTimeout(resolve, 30));
  assert.equal(settled, false);
  write.release();
  await settling;
  assert.equal(lockRecorded, true);
  await pendingWrite;
});

// The next two tests continue the same module session (ended above).
test("AUTH-04-F1 R3 챌린지를 받는 동안 세션이 바뀌면 실행 단계를 보내지 않는다", async (t) => {
  const originalFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = originalFetch; });
  const challenge = deferred();
  let collectSent = false;
  let afterEndSent = false;
  globalThis.fetch = async (input) => {
    const url = String(input);
    if (url === "/auth/status") return Response.json({ configured: true, authenticated: true, expires_at: "2099-01-01T00:00:00Z" });
    if (url.endsWith("/api/system/ops/challenges")) { await challenge.promise; return Response.json({ challenge_id: "f1-challenge" }); }
    if (url.endsWith("/api/system/ops/official-calendar/collect")) { collectSent = true; return Response.json({ result_class: "success" }); }
    if (url.endsWith("/api/after-end")) { afterEndSent = true; return Response.json({}); }
    throw new Error(`unexpected ${url}`);
  };
  await checkWebSession();
  assert.equal(getWebSessionView().state, "authenticated");
  const operation = collectOfficialCalendarNow("f1-calendar");
  await tick();
  // Session ends, then another tab logs in again: this tab is authenticated with a new cookie.
  endWebSession("logout");
  // Any not-yet-sent write is refused while this tab knows the session ended.
  await assert.rejects(apiPost("/api/after-end", {}), (error: DOMException) => {
    assert.equal(error.name, "AbortError");
    assert.equal(isWebSessionUnsentAbort(error), true);
    assert.equal(isWebSessionUnsentAbort(new DOMException(error.message, error.name)), false);
    return true;
  });
  assert.equal(afterEndSent, false);
  await checkWebSession();
  assert.equal(getWebSessionView().state, "authenticated");
  challenge.release();
  await assert.rejects(operation, { name: "AbortError" });
  assert.equal(collectSent, false);
});

test("AUTH-04-F1 N1 세션 종료는 등록 캐시를 지우고 주문 미확정 잠금은 남긴다", () => {
  let cache: string[] | null = ["acct-row"];
  registerWebSessionCache(() => { cache = null; });
  const key = "desk-order-result:f1";
  lockOrderResult(key);
  assert.equal(getWebSessionView().state, "authenticated");
  endWebSession("expired");
  assert.equal(cache, null);
  assert.ok(readOrderResultLock(key) > 0);
});

test("AUTH-04 초기 판정 전에는 데이터 화면을 그리지 않는다", () => {
  const html = renderToStaticMarkup(createElement(SessionProvider, null, createElement("p", null, "계좌 데이터")));
  assert.match(html, /세션 확인 중/);
  assert.doesNotMatch(html, /계좌 데이터/);
});

// Reviewer reproduction (AUTH-04-F1 N1 remainder) with the normal expectation.
test("AUTH-04-F2 세션 종료 뒤 미장 구독 목록 캐시를 다시 쓰지 않는다", async (t) => {
  const originalFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = originalFetch; });
  let calls = 0;
  globalThis.fetch = async (input) => {
    if (String(input) === "/auth/status") return Response.json({ configured: true, authenticated: true });
    assert.ok(String(input).endsWith("/api/markets/watchlists/overseas"));
    calls += 1;
    return Response.json({ status: "success", data: { entries: [{ symbol: calls === 1 ? "AAPL" : "MSFT", name: "synthetic", exchange: "NAS" }] } });
  };
  await checkWebSession();
  const first = await loadUsWatchlist();
  assert.equal(first.entries?.[0]?.symbol, "AAPL");
  endWebSession("logout");
  // The old list is gone; in the ended session no new read is sent either (F3).
  await assert.rejects(loadUsWatchlist(), { name: "AbortError" });
  assert.equal(calls, 1);
});

test("W#35 무응답 변경 요청에는 안내만 표시하고 명시적 이동은 한 번만 한다", async (t) => {
  const response = deferred();
  let sends = 0;
  t.mock.method(globalThis, "fetch", async (input: string, init?: RequestInit) => {
    if (input === "/auth/status") return Response.json({ configured: true, authenticated: true });
    assert.ok(input.endsWith("/api/fixture-write"));
    assert.equal(init?.method, "POST");
    sends += 1;
    await response.promise;
    return Response.json({});
  });
  await checkWebSession();
  const pending = apiPost("/api/fixture-write", {});
  endWebSession("expired");

  let navigations = 0;
  startWebSessionLoginNavigation(() => { navigations += 1; }, 0);
  assert.equal(getWebSessionLoginNavigation(), "waiting");
  leaveWebSessionWhileWaiting();
  await new Promise<void>(resolve => setTimeout(resolve, 0));
  assert.equal(getWebSessionLoginNavigation(), "stalled");
  assert.equal(navigations, 0);
  assert.equal(getWebSessionView().state, "ended");

  leaveWebSessionWhileWaiting();
  assert.equal(getWebSessionLoginNavigation(), "leaving");
  assert.equal(navigations, 1);
  response.release();
  await pending;
  await new Promise<void>(resolve => setTimeout(resolve, 0));
  assert.equal(navigations, 1);
  assert.equal(sends, 1);
});
