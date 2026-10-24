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
 * - 세션이 끝나면 세대를 올려 진행 중 읽기를 끊고, 늦게 온 읽기 응답은 버린다.
 *   변경 요청(POST 등)은 끊지 않는다 — 주문의 결과 미확정 처리를 보존한다.
 */

export type WebSessionEndReason = "expired" | "logout" | "unconfigured";

export type WebSessionView =
  | { state: "checking" }
  | { state: "unavailable" }
  | { state: "authenticated"; expiresAt: number | null }
  | { state: "ended"; reason: WebSessionEndReason };

const STATUS_PATH = "/auth/status";
const CHANNEL_NAME = "wts-session";
const MAX_TIMER_MS = 2_147_000_000;

const CHECKING: WebSessionView = { state: "checking" };

let view: WebSessionView = CHECKING;
let generation = 0;
let reads = new AbortController();
let inflight: Promise<void> | null = null;
let started = 0;
let expiryTimer: ReturnType<typeof setTimeout> | null = null;
let channel: BroadcastChannel | null = null;
let detach: (() => void) | null = null;
const listeners = new Set<() => void>();
const mutations = new Set<Promise<unknown>>();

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

/** 진행 중인 변경 요청. 로그아웃 뒤 이동 전에 결과를 기다리는 데만 쓴다. */
export function trackWebSessionMutation(request: Promise<unknown>): void {
  mutations.add(request);
  const done = () => {
    mutations.delete(request);
  };
  request.then(done, done);
}

export async function settleWebSessionMutations(timeoutMs = 10_000): Promise<void> {
  if (mutations.size === 0) return;
  let timer: ReturnType<typeof setTimeout> | undefined;
  await Promise.race([
    Promise.allSettled([...mutations]),
    new Promise<void>((resolve) => {
      timer = setTimeout(resolve, timeoutMs);
    }),
  ]);
  if (timer !== undefined) clearTimeout(timer);
}

function clearExpiryTimer(): void {
  if (expiryTimer !== null) clearTimeout(expiryTimer);
  expiryTimer = null;
}

export function endWebSession(reason: WebSessionEndReason): void {
  if (view.state === "ended") return;
  generation += 1;
  reads.abort();
  reads = new AbortController();
  clearExpiryTimer();
  publish({ state: "ended", reason });
}

function scheduleExpiryCheck(expiresAt: number | null): void {
  clearExpiryTimer();
  if (expiresAt === null || started === 0) return;
  const delay = Math.min(Math.max(0, expiresAt - Date.now()) + 1_000, MAX_TIMER_MS);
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
  const body = (await response.json()) as { configured?: unknown; authenticated?: unknown; expires_at?: unknown };
  if (typeof body?.authenticated !== "boolean") return null;
  if (body.authenticated) return { state: "authenticated", expiresAt: parseExpiry(body.expires_at) };
  return { state: "ended", reason: body.configured === false ? "unconfigured" : "expired" };
}

/**
 * 서버 상태를 한 번 확인한다. 이미 진행 중이면 그 결과를 같이 기다린다.
 * `loggedOutElsewhere`는 다른 탭의 로그아웃 알림으로 시작한 확인이라는 표시다.
 */
export function checkWebSession(loggedOutElsewhere = false): Promise<void> {
  if (inflight) return inflight;
  const startedGeneration = generation;
  const wasEnded = view.state === "ended";
  inflight = (async () => {
    let next: WebSessionView | null = null;
    try {
      next = await readStatus();
    } catch {
      next = null;
    }
    // 확인 도중 이 탭에서 로그아웃 등으로 세션이 끝났으면 옛 응답을 쓰지 않는다.
    if (startedGeneration !== generation) return;
    if (next === null) {
      if (view.state === "checking") publish({ state: "unavailable" });
      return;
    }
    if (next.state === "ended") {
      endWebSession(loggedOutElsewhere && next.reason === "expired" ? "logout" : next.reason);
      return;
    }
    if (next.state === "authenticated") {
      if (wasEnded && typeof window !== "undefined") {
        // 다른 탭에서 다시 로그인했다. 끝난 세션의 메모리 캐시를 버리고 새로 연다.
        window.location.reload();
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
    // 뒤로 가기 캐시에서 돌아온 화면은 서버 확인 전까지 데이터를 가린다.
    if (view.state !== "ended") publish(CHECKING);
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
