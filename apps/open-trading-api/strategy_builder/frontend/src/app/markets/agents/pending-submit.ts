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
  /** 최초 전송 시각(ms) — 서버 중복 방지 기간 안인지 판단한다. */
  firstSentAt?: number;
}

type KeyValueStore = Pick<Storage, "getItem" | "setItem" | "removeItem">;

/**
 * 서버 중복 방지 기간: 같은 client_request_id 는 기존 실행 생성 뒤 24시간 동안만 새 실행을 만들지 않는다
 * (apps/tradingagents/tradingagents/web/runtime_control_service.py 의 `timedelta(hours=24)`, SW-P23-F2 5a23feb5:77).
 * 서버가 이 값을 내려 주는 API 는 없다. 화면은 브라우저·서버 시계 차이를 감안해 1시간 일찍 기간 밖으로 본다.
 */
export const SERVER_DEDUPE_WINDOW_MS = 24 * 60 * 60 * 1000;
const CLOCK_MARGIN_MS = 60 * 60 * 1000;

/** 재전송해도 서버가 기존 실행을 돌려주는 기간 안인가. 최초 전송 시각을 모르면 기간 밖으로 본다. */
export function resendWithinWindow(pending: PendingSubmit, now: number): boolean {
  return typeof pending.firstSentAt === "number" && now - pending.firstSentAt < SERVER_DEDUPE_WINDOW_MS - CLOCK_MARGIN_MS;
}

const STORAGE_KEY = "agents-pending-submits";

/**
 * 같은 분석인지 — 요청 번호를 뺀 입력 전체. 분석가는 서버(runtime_submit.py:38-39)처럼 선택 집합으로 본다
 * (순서·중복 무시). 서버가 기본 순서로 다시 정렬하므로 순서만 다른 선택은 같은 분석이다.
 */
export function submitKey(payload: TradingAgentsCreateRunRequest): string {
  const { client_request_id: _ignored, ...rest } = payload;
  void _ignored;
  return JSON.stringify({ ...rest, analysts: [...new Set(rest.analysts)].sort() });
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

export function createPendingStore(
  getStore: () => KeyValueStore | null,
  makeId: () => string = newRequestId,
  now: () => number = Date.now,
) {
  const memory = new Map<string, PendingSubmit>();
  // 마지막 저장소 쓰기가 실패했으면 저장소 사본은 낡았다 — 메모리만 믿는다(확정·삭제가 되살아나지 않게).
  let storageInSync = true;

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
    for (const record of storageInSync ? Object.values(readStored()) : []) {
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
      storageInSync = true;
    } catch {
      // 저장소를 쓸 수 없으면 메모리 기록만 쓴다. 낡은 사본은 지워 새로 고침 뒤에도 되살아나지 않게 한다.
      storageInSync = false;
      try {
        getStore()?.removeItem(STORAGE_KEY);
      } catch {
        // 지우기도 안 되면 이 화면 수명 동안 메모리만 쓴다(storageInSync=false).
      }
    }
  };

  return {
    list(): PendingSubmit[] {
      return [...all().values()];
    },
    /** 같은 입력의 미확정 기록(기록하지 않고 조회만). */
    find(payload: TradingAgentsCreateRunRequest): PendingSubmit | null {
      return all().get(submitKey(payload)) ?? null;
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
      const base = current?.id === pending.id ? current : pending;
      const attempts = base.attempts + 1;
      records.set(pending.key, { ...pending, attempts, firstSentAt: base.firstSentAt ?? now() });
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

/** 같은 요청 번호로 다시 보내기 전 확인 문구 — 서버 중복 방지 기간 안·밖을 숫자로 구분한다. */
export function resendConfirmText(pending: PendingSubmit, now: number): string {
  if (resendWithinWindow(pending, now)) {
    const hours = Math.floor((now - (pending.firstSentAt ?? now)) / (60 * 60 * 1000));
    return `${pending.display} 분석 요청을 같은 요청 번호로 다시 보낼까요? 처음 보낸 지 ${hours}시간으로 서버 중복 방지 기간(24시간) 안이라, 이미 접수됐다면 새로 만들지 않습니다.`;
  }
  return `${pending.display} 분석 요청은 처음 보낸 지 23시간이 넘었거나 보낸 시각을 알 수 없어 서버 중복 방지 기간(24시간) 밖일 수 있습니다. 다시 보내면 새 분석으로 실행되어 AI 사용량(요금)이 발생할 수 있습니다. 보낼까요?`;
}
