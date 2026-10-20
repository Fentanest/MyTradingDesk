import type { TradingAgentsCreateRunRequest } from "@/lib/api/trading-agents";

/**
 * 분석 생성 요청의 중복 방지(SW-P21-F3, 서버 SW-P23-F2 와 짝).
 *
 * 제출 한 번마다 client_request_id 를 하나 만들고, 결과가 확정될 때까지 그 번호와 입력을
 * 세션 저장소에 둔다. 화면을 떠났다 돌아오거나 응답이 유실돼도 같은 입력은 같은 번호로 다시
 * 보내므로, 서버가 같은 번호를 새 실행으로 만들지 않는다. 인증 값은 여기에 넣지 않는다.
 */
export interface PendingSubmit {
  id: string;
  key: string;
  display: string;
  payload: TradingAgentsCreateRunRequest;
}

const STORAGE_KEY = "agents-pending-submit";

type KeyValueStore = Pick<Storage, "getItem" | "setItem" | "removeItem">;

function sessionStore(): KeyValueStore | null {
  try {
    return typeof window === "undefined" ? null : window.sessionStorage;
  } catch {
    return null;
  }
}

/** 같은 분석인지 — 요청 번호를 뺀 입력 전체. */
export function submitKey(payload: TradingAgentsCreateRunRequest): string {
  const { client_request_id: _ignored, ...rest } = payload;
  void _ignored;
  return JSON.stringify(rest);
}

export function newRequestId(): string {
  const cryptoApi = globalThis.crypto;
  if (typeof cryptoApi?.randomUUID === "function") return cryptoApi.randomUUID();
  // http 로 연 화면(보안 문맥 아님)에는 randomUUID 가 없다.
  return Array.from(cryptoApi.getRandomValues(new Uint8Array(16)), (byte) => byte.toString(16).padStart(2, "0")).join("");
}

export function readPendingSubmit(store: KeyValueStore | null = sessionStore()): PendingSubmit | null {
  try {
    const raw = store?.getItem(STORAGE_KEY);
    if (!raw) return null;
    const value = JSON.parse(raw) as PendingSubmit;
    return typeof value?.id === "string" && typeof value.key === "string" && value.payload ? value : null;
  } catch {
    return null;
  }
}

/** 같은 입력이 확인되지 않은 채 남아 있으면 그 번호를 다시 쓰고, 아니면 새 번호로 기록한다. */
export function pendingFor(
  payload: TradingAgentsCreateRunRequest,
  display: string,
  makeId: () => string = newRequestId,
  store: KeyValueStore | null = sessionStore(),
): PendingSubmit {
  const key = submitKey(payload);
  const existing = readPendingSubmit(store);
  if (existing && existing.key === key) return existing;
  const pending = { id: makeId(), key, display, payload };
  try {
    store?.setItem(STORAGE_KEY, JSON.stringify(pending));
  } catch {
    // 저장소를 쓸 수 없어도 이번 제출 번호는 그대로 보낸다.
  }
  return pending;
}

/** 결과가 확정된 요청만 지운다(다른 요청이 그 사이 기록됐으면 건드리지 않는다). */
export function clearPendingSubmit(id: string, store: KeyValueStore | null = sessionStore()): void {
  try {
    if (readPendingSubmit(store)?.id === id) store?.removeItem(STORAGE_KEY);
  } catch {
    // 무시 — 다음 확정 때 다시 지운다.
  }
}

/**
 * 생성 요청 실패의 의미. 서버 응답(상태 코드)을 받은 실패만 확정 실패다.
 * 망 오류·시간 초과와 게이트웨이의 502·504(뒤 서버 응답을 못 받음)는 접수됐을 수 있어 「불확실」.
 */
export function createOutcome(error: unknown): "failed" | "uncertain" {
  const status = typeof error === "object" && error !== null ? (error as { statusCode?: unknown }).statusCode : undefined;
  if (typeof status !== "number" || status === 502 || status === 504) return "uncertain";
  return "failed";
}
