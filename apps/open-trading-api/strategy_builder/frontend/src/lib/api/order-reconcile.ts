/**
 * 공용 주문 대사 API — 국장·미장이 같은 DTO 를 소비한다(PLAN §3.3~3.4).
 *
 * - 데스크 공개 읽기 전용 상태: `/api/orders/reconcile/*`
 * - 관리자 전용 종결·재개: `/api/system/ops/order-reconcile/*` (기존 웹 세션 경계)
 *
 * 서버가 `status_label`·`reason_label`·`query_error_label`·`reservation_status_label`에
 * 짧은 한국어 낱말만 담아 준다. 화면은 영문 내부 코드·HTTP 코드·trace ID 를 만들지 않는다.
 */

import { apiGet, apiPost, type ApiRequestOptions } from "./client";

export type ReconcileMarket = "kr" | "us";

export type ConnectionHaltDTO = {
  halted: boolean;
  generation: number;
  reason_label: string | null;
  resumable: boolean;
  halted_at: string | null;
  /** 재개 대상 연결 키(provider|profile). 서버가 주지 않으면 provider/profile로만 조립한다. */
  connection_key?: string;
  provider?: string;
  profile?: string;
};

export type SymbolLockDTO = {
  scope_key: string;
  symbol: string;
  locked: boolean;
  resumable: boolean;
  generation: number;
  status_label: string;
  locked_at: string | null;
  unresolved_count: number;
};

export type ReconcileOperationDTO = {
  operation_id: string;
  operation: string;
  actor: string;
  symbol: string;
  side: string;
  quantity: string;
  price: string;
  order_no: string;
  original_order_no: string;
  state: string;
  reconcile_status: string;
  order_state: string;
  status_label: string;
  query_status: string;
  resumable: boolean;
  operator_closed: boolean;
  reservation_status_label: string | null;
  created_at: string;
  last_query_at: string | null;
  last_success_at: string | null;
  revision: number;
};

export type OrderReconcileStatus = {
  status: string;
  market: ReconcileMarket;
  provider: string;
  profile: string;
  account_ref: string;
  server_time: string;
  query_status: string;
  last_query_at: string | null;
  last_success_at: string | null;
  query_error_label: string | null;
  connection_halt: ConnectionHaltDTO;
  symbol_locks: SymbolLockDTO[];
  operations: ReconcileOperationDTO[];
};

/** 관리자 목록은 각 건의 증거 참조·판정·종결 이력을 더 싣는다(원문 바이트·계좌번호 없음). */
export type AdminReconcileClosure = {
  assertion: string;
  reason: string;
  evidence_ref: string;
  evidence_sha256: string;
  closed_at: string;
};

export type AdminReconcileReservationRelease = {
  status_label: string;
  released: boolean;
  reason: string | null;
};

export type AdminReconcileOperation = ReconcileOperationDTO & {
  provider?: string;
  profile?: string;
  market?: ReconcileMarket | string;
  evidence_ref?: string;
  evidence_sha256?: string;
  reconcile_input?: Record<string, unknown>;
  reconcile_decision?: Record<string, unknown>;
  closures?: AdminReconcileClosure[];
  v1_reservation_release?: AdminReconcileReservationRelease | null;
};

export type AdminOrderReconcileResponse = {
  server_time: string;
  connection_halts: ConnectionHaltDTO[];
  symbol_locks: SymbolLockDTO[];
  operations: AdminReconcileOperation[];
};

export type AdminOrderReconcileQuery = {
  market?: ReconcileMarket | "all";
  provider?: string;
  profile?: string;
  status?: "unresolved" | "confirmed" | "operator_closed" | "contradiction" | "all";
};

export type ReconcileCloseAssertion =
  | "order_found_with_number"
  | "no_such_order_confirmed"
  | "cancel_confirmed"
  | "filled_qty_confirmed";

export type ReconcileCloseBody = {
  assertion: ReconcileCloseAssertion;
  evidence_ref: string;
  evidence_sha256: string;
  reason: string;
  order_no?: string;
  quantity?: string;
  filled?: string;
};

/** Editable form state corresponding to ReconcileCloseBody (all text inputs present). */
export type ReconcileCloseForm = Omit<ReconcileCloseBody, "order_no" | "quantity" | "filled"> & {
  order_no: string;
  quantity: string;
  filled: string;
};

export type AdminReconcileRunBody = {
  provider: string;
  profile: string;
  market: ReconcileMarket;
  symbol?: string;
  operation_id?: string;
};

export type ReconcileResumeTarget = "symbol_lock" | "connection_halt";

export type ReconcileResumeBody = {
  target: ReconcileResumeTarget;
  scope_key?: string;
  connection_key?: string;
  generation: number;
  reason: string;
};

/** Editable form state corresponding to ReconcileResumeBody. */
export type ReconcileResumeForm = Omit<ReconcileResumeBody, "scope_key" | "connection_key"> & {
  scope_key: string;
  connection_key: string;
};

function marketQuery(market: ReconcileMarket): string {
  return `?market=${encodeURIComponent(market)}`;
}

export function getOrderReconcileStatus(
  market: ReconcileMarket,
  options?: ApiRequestOptions,
): Promise<OrderReconcileStatus> {
  return apiGet<OrderReconcileStatus>(`/api/orders/reconcile/status${marketQuery(market)}`, options);
}

/** 읽기 전용 대사 1회 트리거 — 주문 재송신 0, HALT·달력으로 차단하지 않는다. */
export function refreshOrderReconcile(
  market: ReconcileMarket,
  options?: ApiRequestOptions,
): Promise<unknown> {
  return apiPost<unknown>(`/api/orders/reconcile/refresh${marketQuery(market)}`, undefined, options);
}

function adminQuery(params: AdminOrderReconcileQuery = {}): string {
  const search = new URLSearchParams();
  if (params.market) search.set("market", params.market);
  if (params.provider) search.set("provider", params.provider);
  if (params.profile) search.set("profile", params.profile);
  if (params.status) search.set("status", params.status);
  const value = search.toString();
  return value ? `?${value}` : "";
}

export function getAdminOrderReconcileOperations(
  params?: AdminOrderReconcileQuery,
  options?: ApiRequestOptions,
): Promise<AdminOrderReconcileResponse> {
  return apiGet<AdminOrderReconcileResponse>(
    `/api/system/ops/order-reconcile/operations${adminQuery(params)}`,
    options,
  );
}

export function runAdminOrderReconcile(
  body: AdminReconcileRunBody,
  options?: ApiRequestOptions,
): Promise<unknown> {
  return apiPost<unknown>("/api/system/ops/order-reconcile/run", body, options);
}

export function closeOrderReconcileOperation(
  operationId: string,
  body: ReconcileCloseBody,
  options?: ApiRequestOptions,
): Promise<unknown> {
  return apiPost<unknown>(
    `/api/system/ops/order-reconcile/operations/${encodeURIComponent(operationId)}/close`,
    body,
    options,
  );
}

/** D1 — 관리자 명시 재개. 서버가 준 정확한 generation 을 그대로 보낸다. */
export function resumeOrderReconcile(
  body: ReconcileResumeBody,
  options?: ApiRequestOptions,
): Promise<unknown> {
  return apiPost<unknown>("/api/system/ops/order-reconcile/resume", body, options);
}
