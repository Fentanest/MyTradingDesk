/**
 * WTS 웹 로그인 세션의 브라우저 쪽 상태(AUTH-04).
 *
 * 보안 권위는 서버다(nginx auth_request + gateway 세션 저장소). 이 모듈은 화면
 * 가림, 재연결 중단, 세션이 끝난 뒤 도착한 읽기 응답 폐기만 맡는다. 세션 값은
 * HttpOnly 쿠키에만 있고 스크립트는 읽지도 저장하지도 않는다.
 *
 * - 상태 판정은 `GET /auth/status` 하나다. WS/SSE 종료나 WTS `session_required`
 *   응답은 「의심」만 알리고, 실제 전환은 status 응답으로만 한다(증권사 401 은
 *   코드가 달라 여기 오지 않고, 오더라도 status 가 인증이면 아무 일도 없다).
 * - 망 오류·503 은 로그아웃으로 보지 않는다. 첫 판정에서만 「확인 실패」로 둔다.
 * - 다중 탭은 BroadcastChannel 로 비밀 없는 이벤트 이름만 보내고, 받은 탭은
 *   status 로 다시 확인한다. focus·visibility·pageshow 도 같은 확인을 한다.
 * - 확인 도중 새 확인 사유(다른 탭 알림·bfcache 복귀·스트림 종료 등)가 생기면 그 전에
 *   시작한 status 응답은 쓰지 않고, 사유 뒤에 시작한 확인 결과만 쓴다(F1-R1).
 * - 세션이 끝나면 세대를 올려 진행 중 읽기를 끊고, 늦게 온 읽기 응답은 버리며,
 *   모듈 수준 계좌·시세 캐시를 지운다(F1-N1). 변경 요청(POST 등)은 끊지 않는다 —
 *   주문의 결과 미확정 처리를 보존한다. 끝난 세션에서 새 변경 요청은 보내지 않는다.
 */

export type WebSessionEndReason = "expired" | "logout" | "unconfigured";

export type WebAccessMode = "lan" | "domain";

export type WebSessionView =
  | { state: "checking" }
  | { state: "unavailable" }
  | { state: "authenticated"; expiresAt: number | null; accessMode: WebAccessMode | null; publicOrigin: string | null }
  | { state: "ended"; reason: WebSessionEndReason };

const STATUS_PATH = "/auth/status";
const CHANNEL_NAME = "wts-session";
const MAX_TIMER_MS = 2_147_000_000;
const LOGIN_NAVIGATION_NOTICE_MS = 5_000;

const CHECKING: WebSessionView = { state: "checking" };

let view: WebSessionView = CHECKING;
let generation = 0;
let reads = new AbortController();
let inflight: Promise<void> | null = null;
let trailing: Promise<void> | null = null;
let trailingLoggedOut = false;
let requestSeq = 0;
let started = 0;
let expiryTimer: ReturnType<typeof setTimeout> | null = null;
let channel: BroadcastChannel | null = null;
let detach: (() => void) | null = null;
let reloadScheduled = false;
const listeners = new Set<() => void>();
const mutations = new Set<Promise<unknown>>();
const unsentAborts = new WeakSet<object>();
type LoginNavigation = "idle" | "waiting" | "stalled" | "leaving";
let loginNavigation: LoginNavigation = "idle";
let completeLoginNavigation: (() => void) | null = null;
const sessionCaches = new Set<() => void>();

function publish(next: WebSessionView): void {
  view = next;
  listeners.forEach((listener) => listener());
}

export function getWebSessionView(): WebSessionView {
  return view;
}

export function getServerWebSessionView(): WebSessionView {
  return CHECKING;
}

export function subscribeWebSession(listener: () => void): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}

/** 세션이 끝날 때마다 1씩 오른다. 읽기 요청은 시작·도착 세대가 같아야 쓴다. */
export function webSessionGeneration(): number {
  return generation;
}

export function webSessionEnded(): boolean {
  return view.state === "ended";
}

export function markWebSessionUnsentAbort(error: DOMException): DOMException {
  unsentAborts.add(error);
  return error;
}

export function isWebSessionUnsentAbort(error: unknown): boolean {
  return typeof error === "object" && error !== null && unsentAborts.has(error);
}

/**
 * 비동기 조회 체인의 세션 표식(F3). 체인 시작에 잡고, await 뒤 세션 캐시에 쓰기 직전과
 * 오류를 삼키고 다음 조회로 넘어가기 직전에 확인한다. 시작 뒤 세대가 바뀌었거나 지금
 * 세션이 끝난 상태면 `live()`는 false 이고 `check()`는 AbortError 로 체인을 멈춘다.
 */
export function webSessionChain(): { live(): boolean; check(): void } {
  const startedGeneration = generation;
  const live = () => startedGeneration === generation && view.state !== "ended";
  return {
    live,
    check() {
      if (!live()) throw new DOMException("세션이 종료되었습니다", "AbortError");
    },
  };
}

/** 세션이 끝난 뒤 도착한 읽기 응답을 호출자가 쓰지 않게 AbortError 로 바꾼다. */
export function assertWebSessionGeneration(requestGeneration: number): void {
  if (requestGeneration !== generation) {
    throw new DOMException("세션이 종료되었습니다", "AbortError");
  }
}

/** 읽기 요청 신호: 호출자의 신호와 세션 종료 신호 중 먼저 오는 쪽에서 끊긴다. */
export function webSessionReadSignal(signal?: AbortSignal): AbortSignal {
  if (!signal) return reads.signal;
  return typeof AbortSignal.any === "function" ? AbortSignal.any([signal, reads.signal]) : signal;
}

/**
 * 진행 중인 변경 요청(본문 해석까지 끝나는 API 함수의 promise). 로그아웃 뒤 문서
 * 이동 전에 결과를 기다리는 데만 쓴다. 이미 보낸 요청은 끊거나 다시 보내지 않는다.
 */
export function trackWebSessionMutation<T>(request: Promise<T>): Promise<T> {
  mutations.add(request);
  const done = () => {
    mutations.delete(request);
  };
  request.then(done, done);
  return request;
}

/**
 * 진행 중인 변경 요청이 모두 끝나고, 그 결과를 받은 호출자 처리(주문 결과 미확정
 * 잠금 기록 등)까지 돈 뒤에 돌아온다. 시간 한도는 두지 않는다 — 한도로 먼저 이동하면
 * 미확정 기록 전에 문서가 사라질 수 있다(F1-R2).
 */
export async function settleWebSessionMutations(): Promise<void> {
  while (mutations.size > 0) {
    await Promise.allSettled([...mutations]);
    // 호출자의 catch/then(잠금 기록)은 마이크로태스크로 이어진다. 한 번 양보해 끝까지 돌게 한다.
    await new Promise<void>((resolve) => setTimeout(resolve, 0));
  }
}

export function getWebSessionLoginNavigation(): LoginNavigation {
  return loginNavigation;
}

export function getServerWebSessionLoginNavigation(): LoginNavigation {
  return "idle";
}

function publishLoginNavigation(next: LoginNavigation): void {
  loginNavigation = next;
  listeners.forEach((listener) => listener());
}

/** 인증 화면이 내려간 뒤에도 결과를 기다린다. 타이머는 수동 이동 안내만 연다. */
export function startWebSessionLoginNavigation(navigate: () => void, noticeMs = LOGIN_NAVIGATION_NOTICE_MS): void {
  if (!webSessionEnded() || loginNavigation !== "idle") return;
  const notice = setTimeout(() => publishLoginNavigation("stalled"), noticeMs);
  const complete = () => {
    if (completeLoginNavigation !== complete) return;
    completeLoginNavigation = null;
    clearTimeout(notice);
    publishLoginNavigation("leaving");
    navigate();
  };
  completeLoginNavigation = complete;
  publishLoginNavigation("waiting");
  void settleWebSessionMutations().then(complete);
}

export function leaveWebSessionWhileWaiting(): void {
  if (loginNavigation === "stalled") completeLoginNavigation?.();
}

/** 세션이 끝나거나 화면을 다시 가릴 때 지울 모듈 수준 계좌·시세 캐시. */
export function registerWebSessionCache(clear: () => void): void {
  sessionCaches.add(clear);
}

/**
 * 등록된 모듈 수준 캐시를 지운다. 세션 종료 즉시 한 번, 데이터 화면이 내려간 뒤
 * (스트림·타이머 정리 뒤) SessionProvider 가 한 번 더 부른다 — 그 사이 도착한
 * 프레임이 캐시를 되살린 경우를 지운다.
 */
export function clearWebSessionCaches(): void {
  sessionCaches.forEach((clear) => {
    try {
      clear();
    } catch {
      // 한 캐시의 정리 실패가 나머지 정리를 막지 않는다.
    }
  });
}

/** 세대를 올려 진행 중 읽기·다단계 작업을 무효화하고 데이터 캐시를 지운다. */
function invalidateWebSessionData(): void {
  generation += 1;
  reads.abort();
  reads = new AbortController();
  clearWebSessionCaches();
}

function clearExpiryTimer(): void {
  if (expiryTimer !== null) clearTimeout(expiryTimer);
  expiryTimer = null;
}

export function endWebSession(reason: WebSessionEndReason): void {
  if (view.state === "ended") return;
  invalidateWebSessionData();
  clearExpiryTimer();
  publish({ state: "ended", reason });
}

function scheduleExpiryCheck(expiresAt: number | null, failed = false): void {
  clearExpiryTimer();
  if (expiresAt === null || started === 0) return;
  // Check before the browser drops its cookie: a WS/SSE may have extended the
  // server session without an HTTP response capable of setting a cookie.
  const remaining = expiresAt - Date.now();
  // A stale public deadline or status outage must not cause a one-second loop.
  const minimum = failed || remaining <= 0 ? 30_000 : 1_000;
  const delay = Math.min(Math.max(minimum, remaining / 2), MAX_TIMER_MS);
  expiryTimer = setTimeout(() => {
    expiryTimer = null;
    void checkWebSession();
  }, delay);
}

function parseExpiry(value: unknown): number | null {
  if (typeof value !== "string") return null;
  const parsed = Date.parse(value);
  return Number.isFinite(parsed) ? parsed : null;
}

async function readStatus(): Promise<WebSessionView | null> {
  const response = await fetch(STATUS_PATH, { method: "GET", cache: "no-store", credentials: "same-origin" });
  // 형식이 틀린 쿠키는 서버가 지우고 401 로 답한다. 그 쿠키의 세션은 없다.
  if (response.status === 401) return { state: "ended", reason: "expired" };
  if (!response.ok) return null;
  const body = (await response.json()) as { configured?: unknown; authenticated?: unknown; expires_at?: unknown; access_mode?: unknown; public_origin?: unknown };
  if (typeof body?.authenticated !== "boolean") return null;
  if (body.authenticated) {
    return {
      state: "authenticated",
      expiresAt: parseExpiry(body.expires_at),
      accessMode: body.access_mode === "lan" || body.access_mode === "domain" ? body.access_mode : null,
      publicOrigin: typeof body.public_origin === "string" && body.public_origin.length > 0 ? body.public_origin : null,
    };
  }
  return {state: "ended", reason: body.configured === false ? "unconfigured" : "expired"};
}

/**
 * 서버 상태를 확인한다. `loggedOutElsewhere`는 다른 탭의 로그아웃 알림으로 시작한
 * 확인이라는 표시다. 확인이 진행 중일 때 새로 요청하면, 진행 중 응답은 버리고
 * 그 뒤에 한 번 더 확인한다(같은 동안의 요청들은 그 한 번을 같이 기다린다).
 */
export function checkWebSession(loggedOutElsewhere = false): Promise<void> {
  requestSeq += 1;
  if (!inflight) return runCheck(loggedOutElsewhere);
  trailingLoggedOut = trailingLoggedOut || loggedOutElsewhere;
  if (!trailing) {
    trailing = inflight.then(() => {
      trailing = null;
      const hint = trailingLoggedOut;
      trailingLoggedOut = false;
      return runCheck(hint);
    });
  }
  return trailing;
}

function runCheck(loggedOutElsewhere: boolean): Promise<void> {
  const seq = requestSeq;
  const startedGeneration = generation;
  const wasEnded = view.state === "ended";
  inflight = (async () => {
    let next: WebSessionView | null = null;
    try {
      next=await readStatus();
    } catch {
      next = null;
    }
    // 확인 도중 이 탭에서 세션이 끝났거나 새 확인 사유가 생겼으면 옛 응답을 쓰지 않는다.
    if (startedGeneration !== generation || seq !== requestSeq) {
      // 버린 확인이 다른 탭 로그아웃 알림이었으면 그 표시는 뒤따르는 확인에 넘긴다.
      trailingLoggedOut = trailingLoggedOut || loggedOutElsewhere;
      return;
    }
    if (next === null) {
      if (view.state === "checking") publish({ state: "unavailable" });
      if (view.state === "authenticated") scheduleExpiryCheck(view.expiresAt, true);
      return;
    }
    if (next.state === "ended") {
      endWebSession(loggedOutElsewhere && next.reason === "expired" ? "logout" : next.reason);
      return;
    }
    if (next.state === "authenticated") {
      if (wasEnded && typeof window !== "undefined") {
        // 다른 탭에서 다시 로그인했다. 끝난 세션의 메모리를 버리고 새로 열되, 진행 중인
        // 변경 요청의 결과 처리(미확정 기록)가 끝난 뒤에만 문서를 떠난다(F2-R2).
        if (!reloadScheduled) {
          reloadScheduled = true;
          void settleWebSessionMutations().then(() => {
            if (loginNavigation === "idle") window.location.reload();
            else reloadScheduled = false;
          });
        }
        return;
      }
      publish(next);
      scheduleExpiryCheck(next.expiresAt);
    }
  })().finally(() => {
    inflight = null;
  });
  return inflight;
}

/**
 * WTS `session_required` 응답이나 WS/SSE 종료처럼 세션이 끝났을 수 있는 신호.
 * 판정은 status 로만 한다. 세션 감시가 시작되지 않은 환경(단위 시험 등)에서는
 * 아무 일도 하지 않는다.
 */
export function reportWebSessionSuspect(): void {
  if (started === 0 || view.state === "ended" || view.state === "checking") return;
  void checkWebSession();
}

/** 비밀 없는 상태 이벤트만 다른 탭에 알린다. */
export function broadcastWebSession(type: "logout" | "login"): void {
  try {
    channel?.postMessage({ type });
  } catch {
    // 알림 실패는 다른 탭의 focus/status 확인으로 보완된다.
  }
}

export async function logoutWebSession(all: boolean): Promise<boolean> {
  let response: Response;
  try {
    response = await fetch(all ? "/auth/logout-all" : "/auth/logout", {
      method: "POST",
      headers: { "X-WTS-Request": "1" },
      cache: "no-store",
      credentials: "same-origin",
    });
  } catch {
    return false;
  }
  // 401 은 이미 끝난 세션이다. 그 밖의 거절은 세션을 그대로 둔다.
  if (response.status !== 204 && response.status !== 401) return false;
  endWebSession("logout");
  broadcastWebSession("logout");
  return true;
}

export function loginPageHref(): string {
  if (typeof window === "undefined") return "/login";
  const next = `${window.location.pathname}${window.location.search}`;
  return `/login?next=${encodeURIComponent(next)}`;
}

/** SessionProvider 가 부른다. 여러 번 불러도 감시는 하나다. */
export function startWebSession(): () => void {
  started += 1;
  if (started > 1 || typeof window === "undefined") return stopWebSession;
  const recheck = () => {
    if (document.visibilityState === "visible") void checkWebSession();
  };
  const onPageShow = (event: PageTransitionEvent) => {
    if (!event.persisted) return;
    if (loginNavigation === "leaving") publishLoginNavigation("idle");
    // 뒤로 가기 캐시에서 돌아온 화면은 서버 확인 전까지 데이터를 가리고, 멈춰 있던
    // 읽기·다단계 작업과 캐시를 무효화한다.
    if (view.state !== "ended") {
      invalidateWebSessionData();
      publish(CHECKING);
    }
    void checkWebSession();
  };
  window.addEventListener("focus", recheck);
  document.addEventListener("visibilitychange", recheck);
  window.addEventListener("pageshow", onPageShow);
  if (typeof BroadcastChannel === "function") {
    channel = new BroadcastChannel(CHANNEL_NAME);
    channel.onmessage = (event: MessageEvent<{ type?: unknown }>) => {
      void checkWebSession(event.data?.type === "logout");
    };
  }
  detach = () => {
    window.removeEventListener("focus", recheck);
    document.removeEventListener("visibilitychange", recheck);
    window.removeEventListener("pageshow", onPageShow);
    channel?.close();
    channel = null;
    clearExpiryTimer();
  };
  void checkWebSession();
  return stopWebSession;
}

function stopWebSession(): void {
  if (started === 0) return;
  started -= 1;
  if (started > 0) return;
  detach?.();
  detach = null;
  clearExpiryTimer();
}
