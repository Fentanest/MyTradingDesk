/**
 * U2 포트폴리오 페이지 API 경계.
 *
 * snapshots/overview/performance는 모두 무토큰 GET이며 같은 exact-key DTO를
 * 반환한다. 현금·거래·현금흐름·계좌번호·원문 오류 타입은 이 경계에 존재하지
 * 않는다. operator bearer와 challenge는 수동 capture에만 사용한다.
 */

import { screenText } from "@/lib/api/client";
import { decodePortfolioPage, type NativeHolding, type NativeTotal, type PerformanceState } from "./portfolio-contract";
import { apiGet, apiPost, type ApiResponse } from "./client";

export type PortfolioPublicPerformance = {
  schema_version: number;
  as_of_date: string;
  status: "available" | "available_unadjusted" | "insufficient_data" | "no_data" | "unavailable" | string;
  curve: Array<{ date: string; cumulative_return_pct: number }>;
  period_returns_pct: PortfolioPeriodReturns;
};

export type PortfolioPeriodReturns = {
  one_day: number | null;
  one_month: number | null;
  ytd: number | null;
  all: number | null;
};

export type PortfolioPageHolding = {
 native?: NativeHolding;
 broker_purchase_amount?: string | null;
 quantity_decimal?: string | null;
 average_price_decimal?: string | null;
  broker: string;
  broker_label: string;
  account_ref: string;
  market: "kr" | "us" | string;
  symbol: string;
  name: string;
  exchange: string;
  currency: string;
  quantity: number | null;
  average_price: number | null;
  current_price: number | null;
  evaluation_amount: number | null;
  profit_loss: number | null;
  unrealized_price_return_pct: number | null;
  return_unavailable: string;
};

export type PortfolioPageValuation = {
 native_currency_totals?: NativeTotal[];
  broker: string;
  broker_label: string;
  account_ref: string;
  nav_krw: number | null;
  status: string;
  holding_count: number;
  return_adjustment: string;
  /** Paged reads of this account still running ("KRW balance 3 pages received"). Not a failure. */
  in_progress?: string[];
};

export type PortfolioTWRPoint = {
  date: string;
  daily_return_pct: number | null;
  cumulative_return_pct: number | null;
  status: string;
  adjusted: boolean;
  reason: string;
};

export type PortfolioTWR = {
  broker: string;
  account_ref: string;
  points: PortfolioTWRPoint[];
};

export type PortfolioAggregatePerformance = {
  performance: PortfolioPublicPerformance;
  included_accounts: Array<{ broker: string; account_ref: string }>;
  expected_accounts: number;
};

export type PortfolioPageData = {
 aggregate_performance?: PortfolioAggregatePerformance;
 holding_generation?: string;
 valuation_generation?: string;
 native_currency_totals?: NativeTotal[];
 performance_state?: PerformanceState;
  schema_version: number;
  as_of: string;
  next_refresh_at: string;
  stale: boolean;
  holdings: PortfolioPageHolding[];
  valuations: PortfolioPageValuation[];
  twr: PortfolioTWR[];
  /** Absent from older gateways. ready = account records were read (may be empty); read_failed = they could not be read. */
  twr_status?: "ready" | "read_failed";
  period_returns_pct: PortfolioPeriodReturns;
  /** detail is set only for error_class "in_progress" ("… n pages received"). */
  broker_errors: Array<{ broker: string; error_class: string; detail?: string }>;
};

export type PortfolioCaptureResponse = {
  plan: {
    logical_date: string;
    cutoff: string;
    eligible: boolean;
    status: string;
    reason?: string;
  };
  snapshots: Array<{
    broker: string;
    account_ref: string;
    scope: string;
    logical_date: string;
    as_of: string;
    idempotent: boolean;
  }>;
  errors: Array<{ broker: string; error_class: string; message: string }>;
  request_id: string;
  deduplicated: boolean;
};

function requireData<T>(response: ApiResponse<T>): T {
  if (response.status !== "success" || !response.data) {
    throw new Error(screenText(response.message, "포트폴리오 조회 실패"));
  }
  return response.data;
}

export async function getPortfolioPublicPerformance(signal?: AbortSignal): Promise<PortfolioPublicPerformance> {
  return apiGet<PortfolioPublicPerformance>("/api/portfolio/public-performance", { signal });
}

export async function getPortfolioSnapshots(signal?: AbortSignal): Promise<PortfolioPageData> {
  return decodePortfolioPage(requireData(await apiGet<ApiResponse<unknown>>("/api/portfolio/snapshots", { signal })));
}

export async function getPortfolioOverview(signal?: AbortSignal): Promise<PortfolioPageData> {
  return decodePortfolioPage(requireData(await apiGet<ApiResponse<unknown>>("/api/portfolio/overview", { signal })));
}

export async function getPortfolioPerformance(signal?: AbortSignal): Promise<PortfolioPageData> {
  return decodePortfolioPage(requireData(await apiGet<ApiResponse<unknown>>("/api/portfolio/performance", { signal })));
}

export async function capturePortfolioSnapshots(
  idempotencyKey: string,
  challengeID: string,
): Promise<PortfolioCaptureResponse> {
  return requireData(
    await apiPost<ApiResponse<PortfolioCaptureResponse>>(
      "/api/portfolio/snapshots/capture",
      { idempotency_key: idempotencyKey, challenge_id: challengeID },
    ),
  );
}

export function portfolioErrorMessage(cause: unknown): string {
  return screenText(cause instanceof Error ? cause.message : "", "포트폴리오 조회 실패");
}
