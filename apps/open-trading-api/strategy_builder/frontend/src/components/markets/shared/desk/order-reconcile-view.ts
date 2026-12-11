/**
 * 주문 대사 표시 계약 — 국장·미장 공용(단일 판정기 금지, 서버 DTO 표시만).
 *
 * 서버(`/api/orders/reconcile/status`)가 준 상태·라벨·시각만 표시하고, 브라우저
 * 시계나 TTL 로 잠금을 확정/해제하지 않는다. 세 번째 대사 판정기를 만들지 않는다.
 */

import type {
  ConnectionHaltDTO,
  OrderReconcileStatus,
  ReconcileOperationDTO,
  SymbolLockDTO,
} from "../../../../lib/api/order-reconcile";
import type { DeskOrder, MarketId } from "./types";

export const RECONCILE_HALT_LABEL = "증권사 연결 정지";
export const RECONCILE_SYMBOL_LABEL = "주문 결과 미확인";
export const RECONCILE_RESUMABLE_LABEL = "확정 · 재개 가능";
export const RECONCILE_RUNNING_LABEL = "증권사 내역 확인 중";

/** 영문 내부 코드·HTTP 코드·trace ID·해시가 섞인 라벨은 화면에 옮기지 않는다. */
const UNSAFE_LABEL = /(?:HTTP\s*\d{3})|\b(?:[A-Za-z]+_[A-Za-z0-9_]+|n18_[a-z0-9_]+|trace[_ -]?id)\b|\b[0-9a-f]{16,}\b/i;
const KOREAN = /[가-힣]/;

export function safeReconcileLabel(value: string | null | undefined, fallback: string): string {
  const text = (value ?? "").trim();
  if (!text || !KOREAN.test(text) || UNSAFE_LABEL.test(text)) return fallback;
  return text;
}

export function reconcileContextKey(broker: string, profile: string, market: MarketId): string {
  return JSON.stringify([broker, profile, market]);
}

/** localStorage 지연 대신 현재 선택 문맥을 요청 헤더로 고정한다. */
export function reconcileExecutionHeaders(broker: string, profile: string): Record<string, string> {
  return { "X-Execution-Broker": broker, "X-Execution-Profile": profile };
}

export type ReconcileRequestOptions = { headers: Record<string, string> };

type ReconcileCheckDeps = {
  refresh: (market: MarketId, options?: ReconcileRequestOptions) => Promise<unknown>;
  status: (market: MarketId, options?: ReconcileRequestOptions) => Promise<OrderReconcileStatus>;
};

/**
 * 「주문 내역 확인」의 서버 순서 — 읽기 전용 대사 갱신이 끝난 뒤 상태를 읽는다.
 * 병렬로 읽으면 갱신 전 구 상태로 잠금을 풀 수 있다. 갱신 실패는 상태 읽기를
 * 막지 않지만, 상태 조회 실패는 null(미확인)로 남겨 로컬 폴백만 허용한다.
 */
export async function runReconcileCheck(
  market: MarketId,
  options: ReconcileRequestOptions,
  deps: ReconcileCheckDeps,
): Promise<OrderReconcileStatus | null> {
  try {
    await deps.refresh(market, options);
  } catch {
    // 새 증거 수집 실패 — 기존 잠금을 풀 근거가 아니다. 이어서 서버 상태만 읽는다.
  }
  try {
    return await deps.status(market, options);
  } catch {
    return null;
  }
}

function stamp(status: OrderReconcileStatus): [number, number] {
  const time = Date.parse(status.server_time);
  const revision = status.operations.reduce((max, op) => Math.max(max, op.revision ?? 0), 0);
  return [Number.isFinite(time) ? time : 0, revision];
}

/**
 * 배경 폴링 응답이 역순으로 도착해도 구 revision 이 새 revision 을 덮지 않게 한다.
 * 서버 시각이 같으면 operation revision 으로 비교한다.
 */
export function reconcileStatusIsNewer(
  candidate: OrderReconcileStatus | null | undefined,
  current: OrderReconcileStatus | null | undefined,
): boolean {
  if (!candidate) return false;
  if (!current) return true;
  const [candidateAt, candidateRevision] = stamp(candidate);
  const [currentAt, currentRevision] = stamp(current);
  if (candidateAt !== currentAt) return candidateAt > currentAt;
  return candidateRevision >= currentRevision;
}

export function reconcileSymbolLock(
  status: OrderReconcileStatus | null | undefined,
  symbol: string | undefined,
): SymbolLockDTO | null {
  const code = (symbol ?? "").trim().toUpperCase();
  if (!status || !code) return null;
  return status.symbol_locks.find((lock) => lock.locked && lock.symbol.trim().toUpperCase() === code) ?? null;
}

export function reconcileHalt(
  status: OrderReconcileStatus | null | undefined,
): ConnectionHaltDTO | null {
  return status?.connection_halt?.halted ? status.connection_halt : null;
}

/** useDeskLiveData 가 소유하는 문맥별 대사 상태. 문맥이 바뀌면 즉시 빈 값으로 본다. */
export type DeskReconcileView = {
  context_key: string;
  status: OrderReconcileStatus | null;
  loading: boolean;
  error_label: string | null;
};

export type DeskReconcileNotice = {
  kind: "connection_halt" | "symbol_lock";
  label: string;
  detail: string;
  resumable: boolean;
  generation: number;
};

/** D1·D2 — 증권사 연결 정지와 계좌·종목 잠금을 분리해서 보여 준다. */
export function reconcileNotices(
  status: OrderReconcileStatus | null | undefined,
  symbol: string | undefined,
): DeskReconcileNotice[] {
  const notices: DeskReconcileNotice[] = [];
  const halt = reconcileHalt(status);
  if (halt) {
    notices.push({
      kind: "connection_halt",
      label: RECONCILE_HALT_LABEL,
      detail: halt.resumable
        ? "증거 손상 원인이 해소되어 재개할 수 있습니다 · 관리자 명시 재개 대기"
        : "신규 · 정정 · 손절 주문이 차단됩니다 · 관리자 확인 필요",
      resumable: halt.resumable,
      generation: halt.generation,
    });
  }
  const lock = reconcileSymbolLock(status, symbol);
  if (lock) {
    notices.push({
      kind: "symbol_lock",
      label: lock.resumable ? RECONCILE_RESUMABLE_LABEL : RECONCILE_SYMBOL_LABEL,
      detail: lock.resumable
        ? "대사는 확정됐지만 자동 재개하지 않습니다 · 관리자 명시 재개 대기"
        : "이 종목만 신규·정정이 차단됩니다 · 취소는 계속할 수 있습니다",
      resumable: lock.resumable,
      generation: lock.generation,
    });
  }
  return notices;
}

/** 진행 상태는 고정된 보조 위치에만 — running↔idle 마다 안내를 붙였다 떼지 않는다. */
export function reconcileQueryNote(status: OrderReconcileStatus | null | undefined): string | null {
  return status?.query_status === "running" ? RECONCILE_RUNNING_LABEL : null;
}

/** 신규·정정 전송 차단 판정 — 취소 경로는 이 판정을 쓰지 않는다. */
export function reconcileBlocksSend(
  status: OrderReconcileStatus | null | undefined,
  symbol: string | undefined,
): boolean {
  return Boolean(reconcileHalt(status) || reconcileSymbolLock(status, symbol));
}

const VISIBLE_STATES = new Set(["unknown", "accepted", "cancel_pending", "pending", "response_recorded"]);
const VISIBLE_LABEL = /취소 완료|잔량 확인 중|취소 진행 중|예약 유지/;

export function isDeskVisibleReconcileOperation(op: ReconcileOperationDTO): boolean {
  if (op.reservation_status_label) return true;
  if (op.operator_closed && !op.reservation_status_label) return false;
  if (op.reconcile_status === "unresolved") return true;
  if (VISIBLE_STATES.has(op.order_state)) return true;
  return VISIBLE_LABEL.test(op.status_label ?? "");
}

export type DeskReconcileRow = {
  operation_id: string;
  symbol: string;
  side: string;
  operation: string;
  quantity: string;
  price: string;
  order_no: string;
  original_order_no: string;
  label: string;
  reservation_label: string | null;
  resumable: boolean;
  created_at: string | null;
  last_query_at: string | null;
  last_success_at: string | null;
  /** 합성·미확인 행 — 매도가능수량·미체결 합계에 절대 넣지 않는다. */
  synthetic: true;
};

function rowLabel(op: ReconcileOperationDTO): string {
  if (op.reservation_status_label) return safeReconcileLabel(op.reservation_status_label, "종결됨 · 예약 유지 중");
  return safeReconcileLabel(op.status_label, RECONCILE_SYMBOL_LABEL);
}

/**
 * 영속 대사 동작 행. 실제 브로커 주문 행에 같은 `order_no` 가 보이면 그 행에
 * 병합된 것으로 보고 여기서는 표시하지 않는다. 시간 경과로 지우지 않는다.
 */
export function deskReconcileRows(
  operations: ReconcileOperationDTO[] | undefined,
  orders: DeskOrder[] | undefined,
  options: { symbol?: string } = {},
): DeskReconcileRow[] {
  if (!operations?.length) return [];
  const brokerOrderNos = new Set((orders ?? []).map((order) => order.orderNo?.trim()).filter(Boolean));
  const symbol = (options.symbol ?? "").trim().toUpperCase();
  const rows: DeskReconcileRow[] = [];
  for (const op of operations) {
    if (!op.operation_id || !isDeskVisibleReconcileOperation(op)) continue;
    const orderNo = (op.order_no ?? "").trim();
    if (orderNo && brokerOrderNos.has(orderNo)) continue;
    if (symbol && (op.symbol ?? "").trim().toUpperCase() !== symbol) continue;
    rows.push({
      operation_id: op.operation_id,
      symbol: (op.symbol ?? "").trim().toUpperCase(),
      side: op.side === "BUY" ? "매수" : op.side === "SELL" ? "매도" : op.side,
      operation: op.operation,
      quantity: op.quantity,
      price: op.price,
      order_no: orderNo,
      original_order_no: op.original_order_no ?? "",
      label: rowLabel(op),
      reservation_label: op.reservation_status_label
        ? safeReconcileLabel(op.reservation_status_label, "종결됨 · 예약 유지 중")
        : null,
      resumable: op.resumable,
      created_at: op.created_at ?? null,
      last_query_at: op.last_query_at ?? null,
      last_success_at: op.last_success_at ?? null,
      synthetic: true,
    });
  }
  return rows;
}

/**
 * 합성 대사 행은 주문 목록에 합치지 않는다 — 같은 order_no 병합 외에는 별도
 * 표시이며, 매도가능수량·미체결 수량 합계 계산은 브로커 주문 행만 쓴다.
 */
export function mergeDeskOrdersWithReconcile(
  orders: DeskOrder[],
  operations: ReconcileOperationDTO[] | undefined,
  options: { symbol?: string } = {},
): { orders: DeskOrder[]; extras: DeskReconcileRow[] } {
  return { orders, extras: deskReconcileRows(operations, orders, options) };
}

export function deskOpenQuantity(orders: DeskOrder[]): number {
  return orders.reduce((sum, order) => {
    if (order.status === "취소" || order.status === "거부") return sum;
    if (typeof order.openQty === "number" && Number.isFinite(order.openQty)) return sum + Math.max(0, order.openQty);
    return sum;
  }, 0);
}

/** 대사 행은 수량 합계의 원천이 아니다 — 항상 null(알 수 없음). */
export function reconcilePendingQuantity(): null {
  return null;
}

/** 서버 시각 표시용(브라우저 시계로 확정·해제하지 않는다). */
export function serverTimeLabel(value: string | null | undefined): string {
  if (!value) return "—";
  const time = Date.parse(value);
  if (!Number.isFinite(time)) return "—";
  try {
    return new Intl.DateTimeFormat("ko-KR", {
      timeZone: "Asia/Seoul",
      month: "2-digit",
      day: "2-digit",
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
      hour12: false,
    }).format(new Date(time));
  } catch {
    return "—";
  }
}
