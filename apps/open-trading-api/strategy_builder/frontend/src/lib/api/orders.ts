/**
 * Orders API
 *
 * Account Information and Pending Orders API:
 * - GET /account: 통합 계좌 정보 (예수금 + 보유종목)
 * - GET /pending: 미체결 주문 목록
 * - POST /cancel: 주문 취소
 * - POST /account/clear-cache: 캐시 삭제
 */

import { ApiError, apiGet, apiGetSharedExecution, apiPost, type LogEntry } from "./client";
import type { ApiRequestOptions } from "./client";
import type { OrderRequest } from "@/types/order";
import type { ApiResponse } from "./client";
import type { BuyableInfo } from "@/types/account";

export interface MutationRequestOptions extends ApiRequestOptions {
  dryRun?: boolean;
}

export interface OrderResponse {
  status: "success" | "error";
  message: string;
  dry_run?: boolean;
  error_code?: string;
  retryable?: boolean;
  hint?: string;
  trace_id?: string;
  upstream_status?: string;
  data?: {
    order_id: string;
    status: string;
    message: string;
  };
  logs: LogEntry[];
}

export interface AccountInfo {
  deposit: {
    deposit?: number | null;
    total_eval: number | null;
    /** null = 증권사 응답에 값이 없거나 읽을 수 없음(0 으로 확정하지 않음). */
    purchase_amount: number | null;
    eval_amount: number | null;
    profit_loss: number | null;
    /** D+2 settlement cash (gateway addSettlementDeposit); null = unknown, never 0. */
    settlement_deposit?: number | null;
    settlement_deposit_state?: "actual" | "missing" | "negative" | "invalid" | "unavailable";
    /** Toss KRW deposit is official orderable cash; unavailable means no amount was verified. */
    cash_state?: "actual" | "unavailable";
    cash_reason?: string;
    valuation_status?: "complete" | "partial";
  };
  holdings: HoldingItem[];
  holdings_count: number;
  provider?: string;
  cached_at?: string;
  stale?: boolean;
  stale_reason?: string;
  error?: string;
}

export interface HoldingItem {
  stock_code: string;
  stock_name: string;
  quantity: number;
  /** null = 증권사 응답에 값이 없음. 수량은 없으면 조회 실패로 처리된다. */
  avg_price: number | null;
  current_price: number | null;
  eval_amount: number | null;
  profit_loss: number | null;
  profit_rate: number | null;
}

export interface PendingOrder {
  /** Original KIS venue; an empty value must never default to KRX. */
  venue?: string;
  echoed_mbr_no?: string;
  resolved_order_type_label?: string;
  requested_venue?: string;
  accepted_venue?: string;
  order_venue?: string;
  executed_venue?: string;
  orgordno?: string;
  hogagb?: string;
  exchname?: string;
  order_no: string;
  org_no?: string;
  stock_code: string;
  stock_name: string;
  order_type: string;
  order_qty: number;
  order_price: number;
  filled_qty: number;
  unfilled_qty: number;
  order_time: string;
  /** KIS SOR 분할 주문 — 같은 주문번호가 거래소별 여러 행으로 온다 */
  split_venues?: boolean;
}

export interface PendingOrdersResponse {
  status: string;
  stale?: boolean;
  stale_reason?: string;
  tr_id?: string;
  data?: {
    orders: PendingOrder[];
    total_count: number;
  };
}

export interface CancelOrderRequest {
  market?: "kr" | "us";
  venue?: string;
  order_no: string;
  org_no: string;
  stock_code: string;
  /** 미상 잔량은 생략한다(미장 키움/토스 #48). 0 이나 원주문량으로 채우지 않는다. */
  qty?: number;
  session?: "daytime" | "pre" | "regular" | "after";
  route_kind?: "order" | "daytime-order";
  qty_all_ord_yn?: "Y" | "N";
}

export interface ModifyOrderRequest extends CancelOrderRequest {
  capability_revision?: string;
  action?: "BUY" | "SELL";
  order_type?: "limit" | "market";
  price: number;
  ord_dvsn?: string;
}

export interface CancelOrderResponse {
  status: string;
  success: boolean;
  order_no: string;
  message: string;
  dry_run?: boolean;
  error_code?: string;
  retryable?: boolean;
  hint?: string;
  trace_id?: string;
  upstream_status?: string;
  data?: { order_id: string; status: string; message: string };
}

/**
 * 주문 실행
 */
export async function executeOrder(
  request: OrderRequest,
  options?: MutationRequestOptions,
): Promise<OrderResponse> {
  const dryRun = options?.dryRun || request.dry_run;
  return apiPost<OrderResponse>(
    "/api/orders/execute",
    {
      market: request.market ?? "kr",
      stock_code: request.stock_code,
      stock_name: request.stock_name,
      action: request.action,
      order_type: request.order_type,
      price: request.price || 0,
      quantity: request.quantity,
      signal_reason: request.signal_reason || "수동 주문",
      ...(request.capability_revision ? { capability_revision: request.capability_revision } : {}),
      ...(request.venue ? { venue: request.venue } : {}),
      ...(request.session ? { session: request.session } : {}),
      ...(request.route_kind ? { route_kind: request.route_kind } : {}),
      ...(dryRun ? { dry_run: true } : {}),
    },
    options,
  );
}

/**
 * 통합 계좌 정보 조회 (30초 캐싱)
 *
 * Note: 이 함수는 orders API를 통해 계좌 정보를 조회합니다.
 * account.ts의 getAccountInfo와 다른 API를 사용합니다.
 */
export async function getOrdersAccount(): Promise<AccountInfo> {
  type Envelope = { status: string; stale?: boolean; stale_reason?: string; data?: AccountInfo };
  let response: Envelope;
  try {
    response = await apiGetSharedExecution<Envelope>("/api/domestic-stock/order/account", 10_000);
  } catch (error) {
    if (!(error instanceof ApiError) || error.statusCode !== 502 ||
        error.payload?.status !== "error" || error.payload.stale !== true || !error.payload.data) throw error;
    response = error.payload as Envelope;
  }
  if (!response.data) throw new Error("계좌 조회 응답이 비어 있습니다");
  if (response.status !== "success" && !response.stale) {
    throw new Error("계좌 조회 실패");
  }
  return {
    ...response.data,
    stale: response.stale || response.data.stale,
    stale_reason: response.stale_reason ?? response.data.stale_reason,
  };
}

/**
 * 계좌 정보 캐시 삭제
 */
export async function clearAccountCache(): Promise<{
  status: string;
  message: string;
}> {
  return apiPost<{ status: string; message: string }>(
    "/api/orders/account/clear-cache",
  );
}

/**
 * 미체결 주문 목록 조회
 */
export async function getPendingOrders(): Promise<PendingOrdersResponse> {
  return apiGetSharedExecution<PendingOrdersResponse>(
    "/api/domestic-stock/order/pending",
    8_000,
  );
}

/**
 * 주문/체결 이력 상태 — KIS 정규화 어휘(게이트웨이 kis_normalize.go
 * orderHistoryStatus). **비-KIS 브로커(키움/LS/토스)는 원문 상태 문자열이
 * 그대로 올 수 있다** — 소비자는 이 여섯 값 밖의 문자열도 다뤄야 한다.
 */
export type OrderHistoryStatus =
  | "partial_cancelled"
  | "cancelled"
  | "filled"
  | "partial"
  | "pending"
  | "submitted";

export interface OrderHistoryRow {
  echoed_mbr_no?: string;
  resolved_order_type_label?: string;
  requested_venue?: string;
  accepted_venue?: string;
  order_venue?: string;
  executed_venue?: string;
  orgordno?: string;
  hogagb?: string;
  exchname?: string;
  order_no: string;
  original_order_no?: string;
  org_no?: string;
  stock_code: string;
  stock_name: string;
  order_type: string;
  order_qty: number;
  order_price: number;
  avg_price: number;
  total_filled_amount: number;
  filled_qty: number;
  unfilled_qty: number;
  order_date: string;
  order_time: string;
  cancelled: boolean;
  status: OrderHistoryStatus | (string & {});
}

export interface OrderHistoryResponse {
  status: string;
  stale?: boolean;
  stale_reason?: string;
  tr_id?: string;
  data?: {
    orders: OrderHistoryRow[];
    total_count: number;
    filled_count: number;
    open_count: number;
    cancelled_count: number;
  };
}

/**
 * 당일(또는 기간) 주문/체결 이력 조회 — GET /api/domestic-stock/order/history.
 * 게이트웨이가 4사 brokerFor 디스패치 + 캐시 8s/stale 90s 를 갖는다(orders.go).
 * 날짜(YYYYMMDD)를 생략하면 KIS 는 당일로 기본 처리하지만 키움 경로는 빈 값으로
 * 내려가므로 **호출부가 명시 날짜를 넘기는 것을 기본**으로 한다.
 */
export async function getOrderHistory(params?: {
  dateFrom?: string;
  dateTo?: string;
}): Promise<OrderHistoryResponse> {
  const qs = new URLSearchParams();
  if (params?.dateFrom) qs.set("date_from", params.dateFrom);
  if (params?.dateTo) qs.set("date_to", params.dateTo);
  const suffix = qs.toString();
  return apiGetSharedExecution<OrderHistoryResponse>(
    `/api/domestic-stock/order/history${suffix ? `?${suffix}` : ""}`,
    8_000,
  );
}

/**
 * 주문 취소
 */
export async function cancelOrder(
  request: CancelOrderRequest,
  options?: MutationRequestOptions,
): Promise<CancelOrderResponse> {
  return apiPost<CancelOrderResponse>(
    "/api/orders/cancel",
    {
      ...request,
      market: request.market ?? "kr",
      ...(options?.dryRun ? { dry_run: true } : {}),
    },
    options,
  );
}

/**
 * 주문 정정
 */
export async function modifyOrder(
  request: ModifyOrderRequest,
  options?: MutationRequestOptions,
): Promise<CancelOrderResponse> {
  const market = request.market ?? "kr";
  return apiPost<CancelOrderResponse>(
    "/api/orders/modify",
    {
      ...request,
      market,
      ...(market === "kr" ? { ord_dvsn: request.ord_dvsn ?? "00" } : {}),
      ...(options?.dryRun ? { dry_run: true } : {}),
    },
    options,
  );
}

export type OrderBuyableResult = ApiResponse<BuyableInfo> & { stale?: boolean; stale_reason?: string };

/**
 * 국장·미장 공용 매수 가능 조회. HTTP 502 + stale 은 마지막 확인 자료로 돌려준다
 * (account.ts getBalance 와 같은 계약). stale 이 아닌 502 는 그대로 던진다.
 */
export async function getOrderBuyable(params: {
  market: "kr" | "us";
  stockCode: string;
  price?: number;
  exchange?: string;
  session?: "daytime" | "pre" | "regular" | "after";
}): Promise<OrderBuyableResult> {
  const qs = new URLSearchParams({ market: params.market, stock_code: params.stockCode });
  if (params.price != null && params.price > 0) qs.set("price", String(params.price));
  if (params.exchange) qs.set("exchange", params.exchange);
  if (params.session) qs.set("session", params.session);
  try {
    return await apiGet<OrderBuyableResult>(`/api/orders/buyable?${qs.toString()}`);
  } catch (error) {
    if (!(error instanceof ApiError) || error.statusCode !== 502 ||
        error.payload?.stale !== true || !error.payload.data) throw error;
    return error.payload as OrderBuyableResult;
  }
}
