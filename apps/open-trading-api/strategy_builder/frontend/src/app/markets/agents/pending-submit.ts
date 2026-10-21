import type { TradingAgentsCreateRunRequest } from "@/lib/api/trading-agents";

/**
 * 분석 생성 요청의 중복 방지(SW-P21-F3·F4, 서버 SW-P23-F2 와 짝).
 *
 * 기록 수명 규칙: 한 번 발급한 client_request_id 는 그 번호의 결과가 서버 응답으로 확정될 때까지
 * 지우지 않는다. 확정 = 성공 응답, 또는 그 번호의 최초 전송에 대한 검증 거절(400/422)뿐이다.
 * 재전송에 대한 거절·망 오류·알림 닫기·다른 입력 제출은 확정이 아니다.
 *
 * 기록은 입력별(요청 번호를 뺀 payload)로 여러 건을 담는다. 모듈 메모리에 먼저 쓰고(화면 재마운트에도
 * 유지) 세션 저장소에 사본을 둔다(새로 고침 뒤에도 유지). 저장소를 쓸 수 없으면 메모리 기록만 쓴다.
 * 메모리 기록은 Map 대입이라 이 페이지가 살아 있는 동안 실패하지 않는다. 인증 값은 넣지 않는다.
 */
export interface PendingSubmit {
  id: string;
  key: string;
  display: string;
  payload: TradingAgentsCreateRunRequest;
  /** 이 번호로 보낸 횟수 — 최초 전송(1)의 400/422 만 확정 실패다. */
  attempts: number;
}

type KeyValueStore = Pick<Storage, "getItem" | "setItem">;

const STORAGE_KEY = "agents-pending-submits";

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

/** 오류가 그 번호의 결과를 확정하는가 — 최초 전송의 검증 거절(400/422)뿐. */
export function settlesOnError(error: unknown, attempt: number): boolean {
  const status = typeof error === "object" && error !== null ? (error as { statusCode?: unknown }).statusCode : undefined;
  return attempt === 1 && (status === 400 || status === 422);
}

export function createPendingStore(getStore: () => KeyValueStore | null, makeId: () => string = newRequestId) {
  const memory = new Map<string, PendingSubmit>();

  const readStored = (): Record<string, PendingSubmit> => {
    try {
      const raw = getStore()?.getItem(STORAGE_KEY);
      const parsed = raw ? (JSON.parse(raw) as Record<string, PendingSubmit>) : {};
      return parsed && typeof parsed === "object" ? parsed : {};
    } catch {
      return {};
    }
  };

  /** 메모리와 저장소 기록을 합친다. 같은 입력이면 보낸 횟수가 많은 쪽(더 최근)을 쓴다. */
  const all = (): Map<string, PendingSubmit> => {
    const merged = new Map<string, PendingSubmit>();
    for (const record of Object.values(readStored())) {
      if (typeof record?.id === "string" && typeof record.key === "string" && record.payload) merged.set(record.key, record);
    }
    for (const record of memory.values()) {
      const stored = merged.get(record.key);
      if (!stored || stored.id !== record.id || record.attempts >= stored.attempts) merged.set(record.key, record);
    }
    return merged;
  };

  const save = (records: Map<string, PendingSubmit>) => {
    memory.clear();
    for (const [key, record] of records) memory.set(key, record);
    try {
      getStore()?.setItem(STORAGE_KEY, JSON.stringify(Object.fromEntries(records)));
    } catch {
      // 저장소를 쓸 수 없으면 메모리 기록만 쓴다.
    }
  };

  return {
    list(): PendingSubmit[] {
      return [...all().values()];
    },
    /** 같은 입력의 미확정 기록이 있으면 그 번호, 없으면 새 번호를 기록해 돌려준다. */
    pendingFor(payload: TradingAgentsCreateRunRequest, display: string): PendingSubmit {
      const records = all();
      const key = submitKey(payload);
      const existing = records.get(key);
      if (existing) return existing;
      const pending: PendingSubmit = { id: makeId(), key, display, payload, attempts: 0 };
      records.set(key, pending);
      save(records);
      return pending;
    },
    /** 전송 직전 — 보낸 횟수를 올려 기록하고 이번이 몇 번째인지 돌려준다. */
    markAttempt(pending: PendingSubmit): number {
      const records = all();
      const current = records.get(pending.key);
      const attempts = (current?.id === pending.id ? current.attempts : pending.attempts) + 1;
      records.set(pending.key, { ...pending, attempts });
      save(records);
      return attempts;
    },
    /** 결과가 확정된 번호만 지운다. */
    resolve(id: string): void {
      const records = all();
      for (const [key, record] of records) if (record.id === id) records.delete(key);
      save(records);
    },
  };
}

function sessionStore(): KeyValueStore | null {
  try {
    return typeof window === "undefined" ? null : window.sessionStorage;
  } catch {
    return null;
  }
}

/** 화면이 쓰는 기본 기록(모듈 수준 — 화면 재마운트에도 유지). */
export const pendingSubmits = createPendingStore(sessionStore);
