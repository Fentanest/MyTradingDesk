/**
 * API Client for P1 Strategy Builder
 */

import {
  ApiError,
  ApiHttpError,
  type ApiErrorPayload,
  extractNestedErrorMessage,
  getStoredValue,
  inferApiBase,
  inferWsBase,
  mergeJsonHeaders,
  normalizeApiErrorPayload,
  parseJsonResponse,
  resolveApiUrl,
  withTradeModeHeaders,
  type SharedApiRequestOptions,
} from "@/generated/frontend-shared/api/client-core";
import type {
  ExecutionAccountProfile,
  ExecutionBrokerProvider,
} from "@/types/execution";
import {
  normalizeExecutionBrokerProvider,
} from "@/types/execution";
import {
  assertWebSessionGeneration,
  markWebSessionUnsentAbort,
  registerWebSessionCache,
  reportWebSessionSuspect,
  trackWebSessionMutation,
  webSessionEnded,
  webSessionGeneration,
  webSessionReadSignal,
} from "./web-session";

// P1: Frontend 3000 → API Gateway 2997
const API_BASE = process.env.NEXT_PUBLIC_API_URL || "";
const DEFAULT_API_PORT = 2997;
const REQUEST_FAILED_MESSAGE = "요청을 처리하지 못했습니다. 잠시 후 다시 시도해 주세요.";
export const TRADE_MODE_STORAGE_KEY = "kis-auth-mode";
export const USER_ID_STORAGE_KEY = "kis-auth-user-id";
export const REALTIME_USER_ID_STORAGE_KEY = "kis-realtime-user-id";
export const EXECUTION_BROKER_STORAGE_KEY = "execution-broker-provider";
export const EXECUTION_PROFILE_STORAGE_KEY = "execution-account-profile";

export function buildApiUrl(path: string): string {
  return resolveApiUrl(API_BASE, path);
}

export interface ApiResponse<T> {
  status: "success" | "error";
  data?: T;
  message?: string;
  logs?: LogEntry[];
}

export interface LogEntry {
  type: "info" | "success" | "error" | "warning";
  message: string;
  timestamp: string;
}

export type ApiRequestOptions = SharedApiRequestOptions;

/**
 * 화면에 옮겨도 되는 서버·예외 문구인지 — HTTP 상태 조각은 떼고, 한글이 없거나 알려진
 * 영문 원문 오류 꼴만 가린다. 한국어 사실 안의 이름(종목·지표·작업·전략·조건·수식 함수,
 * 소문자로 지은 이름 포함)은 남긴다.
 * Raw transport/runtime error forms (Go, Rust reqwest/serde, Node, browser).
 */
const RAW_ERROR_FORM = /(dial tcp|connection (?:refused|reset)|i\/o timeout|timed out|timeout (?:exceeded|awaiting)|\bECONN[A-Z]+|\bENOTFOUND\b|Failed to fetch|NetworkError|socket hang up|context deadline exceeded|broken pipe|no such host|Unexpected end of JSON|status code \d{3}|error sending request|error decoding response|invalid character '|cannot unmarshal|x509: |certificate signed by unknown authority)/i;
/** Case-sensitive raw tokens: EOF in capitals is an I/O error, not a word. */
const RAW_ERROR_TOKEN = /\bEOF\b/;
const isRawError = (text: string) => RAW_ERROR_FORM.test(text) || RAW_ERROR_TOKEN.test(text);

/**
 * 응답 본문을 그대로 옮긴 문구인지 — JSON 객체·배열 원문이나 HTML 오류 페이지.
 * 「[코드] 한글 사유」처럼 대괄호로 시작하는 사람용 문구는 원문으로 보지 않는다.
 */
function isRawResponseBody(text: string): boolean {
  const trimmed = text.trim();
  if (/^<[!a-z]/i.test(trimmed) && /<\/[a-z]+>|<!doctype/i.test(trimmed)) return true;
  if (!/^[{[]/.test(trimmed)) return false;
  try {
    const parsed: unknown = JSON.parse(trimmed);
    return typeof parsed === "object" && parsed !== null;
  } catch {
    return false;
  }
}

/** Leading protocol tag such as `[ORDER_REJECTED] ` in server messages. */
export const BRACKET_TAG_PATTERN = /\[[A-Z][A-Z0-9_-]*\]\s*/g;

/** Korean screen text, or null when only a fallback can be shown. */
export function koreanOnlyText(message: string | null | undefined): string | null {
  if (isRawResponseBody(message ?? "")) return null;
  const text = (message ?? "")
    .replace(BRACKET_TAG_PATTERN, "")
    .replace(/수수료 미확인/g, "수수료 계산 불가")
    .replace(/\(?\s*HTTP\s*\d{3}\s*\)?/g, "").trim()
    // 밑줄이 든 계약 사유 코드 머리말(「CODE_X: path: 설명」)만 지운다. AAPL:·NXT: 는 남긴다.
    .replace(/^[A-Z][A-Z0-9]*_[A-Z0-9_]+:\s*(?:[A-Za-z_$][\w.$\[\]=-]*:\s*)?(?=.*[가-힣])/, "");
  if (!/[가-힣]/.test(text)) return null;
  // 표시 전용: 원문 응답과 주문·데이터 가드는 그대로 보존한다.
  if (/미검증|검증 상태|완전성|출처 확인|근거 미확인|상태 미확인|\b(?:proof|provider|unverified|backfill|cache|gap)\b|\b(?:[a-z]+_)*(?:provider|proof|unverified|backfill|cache|gap)(?:_[a-z]+)*\b/i.test(text)) return null;
  // 「한글: 원문」 — 첫 「:」 뒤 꼬리에 한글이 없고 원문 오류 꼴·주소·key=value 면 앞부분만.
  const colon = text.search(/[:：]/);
  if (colon >= 0) {
    const lead = text.slice(0, colon).trim();
    const tail = text.slice(colon + 1);
    if (/[가-힣]/.test(lead) && !isRawError(lead) && !/[가-힣]/.test(tail) && (isRawError(tail) || isRawTail(tail))) return lead;
    if (!isRawError(text)) return text;
  } else if (!isRawError(text)) {
    return text;
  }
  const lead = text.split(/\s*(?:[:：(]|\s[—-]\s)/)[0].trim();
  return /[가-힣]/.test(lead) && !isRawError(lead) ? lead : null;
}

/** An address, scheme, host:port or space-separated key=value marks a raw tail. */
function isRawTail(tail: string): boolean {
  return /[a-z][a-z0-9+.-]*:\/\//i.test(tail)
    || /\b(?:localhost|[a-z0-9][\w.-]*):\d{4,5}\b/i.test(tail)
    || /(?:^|\s)[a-z_]+=\S/i.test(tail);
}

export function screenText(message: string | null | undefined, fallback: string): string {
  return koreanOnlyText(message) ?? fallback;
}

/** Extract an Error message and screen it; non-Error causes use the fallback. */
export function screenErrorMessage(error: unknown, fallback: string): string {
  return screenText(error instanceof Error ? error.message : "", fallback);
}

/** Unwrap a successful API envelope or throw its screened message with fallback. */
export function requireData<T>(response: ApiResponse<T>, fallback: string): T {
  if (response.status !== "success" || !response.data) {
    throw new Error(screenText(response.message, fallback));
  }
  return response.data;
}

export function getStoredTradeMode(): string | null {
  return "prod";
}

export function getStoredUserId(): string | null {
  return getStoredValue(USER_ID_STORAGE_KEY);
}

export function getStoredRealtimeUserId(): string | null {
  return getStoredValue(REALTIME_USER_ID_STORAGE_KEY);
}

export function getStoredExecutionBroker(): ExecutionBrokerProvider {
  const stored = getStoredValue(EXECUTION_BROKER_STORAGE_KEY);
  // 저장값이 아예 없는 첫 방문만 승인된 UI 기본값 KIS를 적용한다. 손상·미지 문자열은
  // normalize 단계에서 예외로 닫혀 요청 헤더가 몰래 KIS가 되지 않는다.
  if (stored == null || stored.trim() === "") return "kis";
  return normalizeExecutionBrokerProvider(stored);
}

export function getStoredExecutionProfile(): ExecutionAccountProfile {
  return "prod";
}

function withTradeMode(headers: Record<string, string> = {}): Record<string, string> {
  return {
    ...(withTradeModeHeaders(headers, {
      userIdStorageKey: USER_ID_STORAGE_KEY,
    }) as Record<string, string>),
    "X-Trade-Mode": "prod",
  };
}

function withExecutionHeaders(
  headers: Record<string, string> = {},
): Record<string, string> {
  if (headers["X-Execution-Profile"] && headers["X-Execution-Profile"] !== "prod") throw new Error("실전 계좌만 지원합니다");
  return {
    ...headers,
    "X-Execution-Broker": headers["X-Execution-Broker"] ? normalizeExecutionBrokerProvider(headers["X-Execution-Broker"]) : getStoredExecutionBroker(),
    "X-Execution-Profile": headers["X-Execution-Profile"] || getStoredExecutionProfile(),
  };
}

function mergeHeaders(options?: ApiRequestOptions): HeadersInit {
  const merged = mergeJsonHeaders(options?.headers, {
    userIdStorageKey: USER_ID_STORAGE_KEY,
  }) as Record<string, string>;
  return withExecutionHeaders({
    ...merged,
    "X-Trade-Mode": "prod",
  });
}

/**
 * 표준 봉투 밖 오류(`{"error":{"code","message"}}`, HTML 오류 페이지 등)는 공용 해석기가
 * 본문 원문을 message 로 넘긴다. 화면에는 원문 대신 안쪽 사람용 문구만 넘긴다.
 */
function responseErrorMessage(message: string, payload?: ApiErrorPayload): string {
  if (!isRawResponseBody(message)) return message;
  return extractNestedErrorMessage(payload) ?? REQUEST_FAILED_MESSAGE;
}

async function handleResponse<T>(response: Response): Promise<T> {
  try {
    return await parseJsonResponse<T>(response, {
      fallbackMessage: REQUEST_FAILED_MESSAGE,
      useApiHttpError: true,
    });
  } catch (error) {
    if (error instanceof ApiHttpError) {
      // WTS 로그인 세션 거절만 세션 확인으로 보낸다. 증권사 401 은 다른 코드다.
      if (error.statusCode === 401 && error.payload?.code === "session_required") {
        reportWebSessionSuspect();
      }
      throw new ApiError(error.statusCode, responseErrorMessage(error.message, error.payload), error.payload);
    }
    throw error;
  }
}

/**
 * 모든 API fetch 의 단일 진입점. 변경 요청에는 CSRF 고정 표시(X-WTS-Request)를
 * 붙이고, 읽기는 세션이 끝나면 끊기는 신호를 쓴다. 변경 요청은 끊지 않는다.
 */
function sendApiRequest(method: string, path: string, options?: ApiRequestOptions, body?: string): Promise<Response> {
  const read = method === "GET";
  const headers = mergeHeaders(options) as Record<string, string>;
  if (!read) headers["X-WTS-Request"] = "1";
  return fetch(`${inferApiBase(API_BASE, DEFAULT_API_PORT)}${path}`, {
    method,
    headers,
    body,
    signal: read ? webSessionReadSignal(options?.signal) : options?.signal,
  });
}

/**
 * 변경 요청. 응답 본문 해석과 후처리까지 한 promise 로 로그아웃 대기에 등록한다.
 * 끝난 세션에서는 아직 보내지 않은 변경을 보내지 않는다 — 다단계 작업의 남은 단계가
 * 다른 탭에서 새로 로그인한 쿠키로 실행되는 것을 막는다(F1-R3). 보낸 뒤에는 끊지 않는다.
 */
function sendMutation<T>(method: string, path: string, options: ApiRequestOptions | undefined, body: string | undefined, after?: () => void): Promise<T> {
  if (webSessionEnded()) {
    const error = new DOMException("세션이 종료되어 요청을 보내지 않았습니다", "AbortError");
    return Promise.reject(markWebSessionUnsentAbort(error));
  }
  return trackWebSessionMutation((async () => {
    const result = await handleResponse<T>(await sendApiRequest(method, path, options, body));
    after?.();
    return result;
  })());
}

/**
 * 읽기 응답은 시작할 때와 같은 세션 세대일 때만 호출자에게 넘긴다. 끝난 세션에서는
 * 새 읽기를 보내지 않는다 — 오류를 삼키고 이어지는 후속 조회가 다른 탭의 새 쿠키로
 * 캐시를 다시 채우지 못하게 한다(F3, 변경 요청의 F1-R3 규칙과 같은 기준).
 */
async function readWithinSession<T>(read: () => Promise<T>): Promise<T> {
  if (webSessionEnded()) throw new DOMException("세션이 종료되어 요청을 보내지 않았습니다", "AbortError");
  const generation = webSessionGeneration();
  let result: T;
  try {
    result = await read();
  } catch (error) {
    assertWebSessionGeneration(generation);
    throw error;
  }
  assertWebSessionGeneration(generation);
  return result;
}

/** N16 consumes raw response bytes before its evidence decoder. This helper
 * reuses normal GET headers, cancellation and HTTP errors; apiGet stays intact. */
export async function apiGetResponse(path: string, options?: ApiRequestOptions): Promise<Response> {
  return readWithinSession(async () => {
    const response = await sendApiRequest("GET", path, options);
    if (!response.ok) await handleResponse<never>(response);
    return response;
  });
}

export async function apiGet<T>(
  path: string,
  options?: ApiRequestOptions,
): Promise<T> {
  return readWithinSession(async () => handleResponse<T>(await sendApiRequest("GET", path, options)));
}

type SharedExecutionRead = {
  expiresAt: number;
  promise: Promise<unknown>;
};

const sharedExecutionReads = new Map<string, SharedExecutionRead>();

function executionReadKey(path: string): string {
  return [
    webSessionGeneration(),
    getStoredUserId() ?? "",
    getStoredTradeMode() ?? "",
    getStoredExecutionBroker(),
    getStoredExecutionProfile(),
    path,
  ].join("|");
}

/**
 * Shared account/order cache and singleflight boundary for simultaneously
 * mounted KR/US desk consumers. Failures are evicted immediately; broker,
 * profile and user are part of the key so account data cannot cross scopes.
 */
export function apiGetSharedExecution<T>(
  path: string,
  ttlMs: number,
): Promise<T> {
  const key = executionReadKey(path);
  const now = Date.now();
  const hit = sharedExecutionReads.get(key);
  if (hit && now < hit.expiresAt) {
    return hit.promise as Promise<T>;
  }
  const promise = apiGet<T>(path).catch((error) => {
    if (sharedExecutionReads.get(key)?.promise === promise) {
      sharedExecutionReads.delete(key);
    }
    throw error;
  });
  sharedExecutionReads.set(key, {
    expiresAt: now + Math.max(0, ttlMs),
    promise,
  });
  return promise;
}

export function clearSharedExecutionReads(): void {
  sharedExecutionReads.clear();
}
registerWebSessionCache(clearSharedExecutionReads);

export async function apiPost<T>(
  path: string,
  body?: unknown,
  options?: ApiRequestOptions,
): Promise<T> {
  return sendMutation<T>("POST", path, options, body ? JSON.stringify(body) : undefined, () => {
    if (path.includes("/order/") || path.endsWith("/account/clear-cache")) {
      clearSharedExecutionReads();
    }
  });
}

export async function apiPut<T>(
  path: string,
  body?: unknown,
  options?: ApiRequestOptions,
): Promise<T> {
  return sendMutation<T>("PUT", path, options, body ? JSON.stringify(body) : undefined);
}

export async function apiPatch<T>(
  path: string,
  body?: unknown,
  options?: ApiRequestOptions,
): Promise<T> {
  return sendMutation<T>("PATCH", path, options, body ? JSON.stringify(body) : undefined);
}

export async function apiDeleteWithBody<T>(
  path: string,
  body: unknown,
  options?: ApiRequestOptions,
): Promise<T> {
  return sendMutation<T>("DELETE", path, options, JSON.stringify(body));
}

export async function apiDelete<T>(
  path: string,
  options?: ApiRequestOptions,
): Promise<T> {
  return sendMutation<T>("DELETE", path, options, undefined);
}

/**
 * WebSocket base URL 반환.
 * - NEXT_PUBLIC_API_URL 설정 시: http→ws 변환 (dev/prod 자동 대응)
 * - 미설정 시: 현재 접속한 host의 2997 포트를 API Gateway 로 간주
 *
 * ⚠️ 로컬 개발 시 .env.local에 설정 가능:
 *    NEXT_PUBLIC_API_URL=http://localhost:2997
 */
export function getWsBase(): string {
  return inferWsBase(API_BASE, DEFAULT_API_PORT);
}

export { ApiError };
export { normalizeApiErrorPayload };
export type { ApiErrorPayload };
