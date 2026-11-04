import type { TradingAgentsCreateRunRequest } from "@/lib/api/trading-agents";

/**
 * 분석 생성 요청의 접수 미확인 기록(SW-P21-F3~F6, 서버 SW-P23-F2 client_request_id 와 짝).
 *
 * - 한 번 발급한 번호는 그 번호의 결과가 서버 응답으로 확정될 때까지 지우지 않는다.
 *   확정 = 성공 응답, 또는 그 번호의 최초 전송에 대한 검증 거절(400/422)뿐이다.
 * - 안전 장치는 「입력이 같은가」가 아니라 「미확인 기록이 있는가」에 건다. 화면은 미확인 기록이 하나라도
 *   있으면 새 분석을 시작하기 전에 확인을 받는다. 입력 비교는 어떤 기록을 기본으로 보일지에만 쓴다
 *   (서버의 종목 별칭·가상자산 정규화를 화면에서 흉내 내지 않는다).
 * - 저장소(sessionStorage)는 이 기록 묶음을 처음 쓸 때 한 번만 읽는다. 그 뒤로는 메모리가 정본이고
 *   저장소 쓰기는 최선 노력이다. 새로 고침 뒤 남은 옛 기록은 자동으로 다시 보내지 않고 확인으로만 이어진다.
 * - 인증 값은 넣지 않는다.
 */
export interface PendingSubmit {
  id: string;
  key: string;
  display: string;
  payload: TradingAgentsCreateRunRequest;
  /** 이 번호로 보낸 횟수 — 최초 전송(1)의 400/422 만 확정 실패다. */
  attempts: number;
  /** 최초 전송 시각(ms) — 경과 시간 표시용. */
  firstSentAt?: number;
}

type KeyValueStore = Pick<Storage, "getItem" | "setItem">;

const STORAGE_KEY = "agents-pending-submits";

/** 같은 입력인지(기본 선택용) — 요청 번호를 뺀 입력, 분석가는 선택 집합으로. */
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

/** 응답으로 결과를 알 수 없는 실패 — 망 오류·시간 초과(상태 코드 없음)와 게이트웨이 502·504. */
export function isUncertainFailure(error: unknown): boolean {
  const status = typeof error === "object" && error !== null ? (error as { statusCode?: unknown }).statusCode : undefined;
  return typeof status !== "number" || status === 502 || status === 504;
}

function elapsedText(ms: number): string {
  const minutes = Math.floor(ms / 60_000);
  if (minutes < 1) return "1분 미만";
  if (minutes < 60) return `${minutes}분`;
  return `${Math.floor(minutes / 60)}시간 ${minutes % 60}분`;
}

/** 미확인 요청의 사실 — 종목, 처음 보낸 뒤 경과 시간, 접수 여부 미확인, 추가 과금 가능성. 보장 문장은 쓰지 않는다. */
export function resendConfirmText(pending: PendingSubmit, now: number): string {
  const sent = typeof pending.firstSentAt === "number" ? `처음 보낸 지 ${elapsedText(Math.max(0, now - pending.firstSentAt))}` : "보낸 시각 없음";
  return `${pending.display} · ${sent} · 접수 결과를 확인하지 못했습니다. 새로 보내면 새 분석으로 실행되어 AI 사용량(요금)이 발생할 수 있습니다.`;
}

export function createPendingStore(
  getStore: () => KeyValueStore | null,
  makeId: () => string = newRequestId,
  now: () => number = Date.now,
) {
  const memory = new Map<string, PendingSubmit>();
  let loaded = false;

  /** 저장소는 처음 한 번만 읽는다(접근할 수 없으면 「저장 안 됨」으로 두고 다시 읽지 않는다). */
  const records = (): Map<string, PendingSubmit> => {
    if (!loaded) {
      loaded = true;
      try {
        const raw = getStore()?.getItem(STORAGE_KEY);
        const parsed = raw ? (JSON.parse(raw) as Record<string, PendingSubmit>) : {};
        for (const record of Object.values(parsed ?? {})) {
          if (typeof record?.id === "string" && typeof record.key === "string" && record.payload) memory.set(record.id, record);
        }
      } catch {
        // 읽지 못하면 빈 기록으로 시작한다.
      }
    }
    return memory;
  };

  const persist = () => {
    try {
      getStore()?.setItem(STORAGE_KEY, JSON.stringify(Object.fromEntries(memory)));
    } catch {
      // 최선 노력 — 메모리가 정본이다.
    }
  };

  const add = (payload: TradingAgentsCreateRunRequest, display: string): PendingSubmit => {
    const pending: PendingSubmit = { id: makeId(), key: submitKey(payload), display, payload, attempts: 0 };
    records().set(pending.id, pending);
    persist();
    return pending;
  };

  return {
    list(): PendingSubmit[] {
      return [...records().values()];
    },
    /** 확인창에 기본으로 보일 미확인 요청 — 같은 입력이 있으면 그것, 없으면 가장 최근 것. 미확인이 없으면 null. */
    defaultFor(payload: TradingAgentsCreateRunRequest): PendingSubmit | null {
      const all = [...records().values()];
      if (!all.length) return null;
      const key = submitKey(payload);
      const recent = (items: PendingSubmit[]) => items.reduce((a, b) => ((b.firstSentAt ?? 0) >= (a.firstSentAt ?? 0) ? b : a));
      const same = all.filter((record) => record.key === key);
      return recent(same.length ? same : all);
    },
    /** 새 분석 — 새 번호를 발급해 기록한다(이전 미확인 기록은 그대로 둔다). */
    newPending: add,
    /** 전송 직전 — 보낸 횟수·최초 전송 시각을 기록하고 이번이 몇 번째인지 돌려준다. */
    markAttempt(pending: PendingSubmit): number {
      const current = records().get(pending.id) ?? pending;
      const attempts = current.attempts + 1;
      records().set(pending.id, { ...current, attempts, firstSentAt: current.firstSentAt ?? now() });
      persist();
      return attempts;
    },
    /** 결과가 확정된 번호만 지운다. */
    resolve(id: string): void {
      records().delete(id);
      persist();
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

/** 화면이 쓰는 기본 기록(모듈 수준 — 화면 재마운트에도 유지, 새로 고침 때 저장소에서 한 번 읽음). */
export const pendingSubmits = createPendingStore(sessionStore);
