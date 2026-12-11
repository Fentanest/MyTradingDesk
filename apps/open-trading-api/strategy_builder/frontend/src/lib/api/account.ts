/**
 * Account API
 */

import { ApiError, apiGet, apiGetSharedExecution, type ApiResponse } from "./client";
import type { AccountInfo, Holding, Balance, BuyableInfo } from "@/types/account";

export async function getAccountInfo(): Promise<ApiResponse<AccountInfo>> {
  return apiGetSharedExecution<ApiResponse<AccountInfo>>(
    "/api/domestic-stock/account/info",
    30_000,
  );
}

export async function getHoldings(): Promise<ApiResponse<Holding[]>> {
  return apiGet<ApiResponse<Holding[]>>("/api/domestic-stock/account/holdings");
}

export type BalanceResult = ApiResponse<Omit<Balance, "deposit" | "total_eval"> & {
  deposit: number | null; total_eval: number | null; cached_at?: string;
  cash_state?: "actual" | "unavailable"; valuation_status?: "complete" | "partial";
}> & { stale?: boolean; stale_reason?: string };

export async function getBalance(): Promise<BalanceResult> {
  try {
    return await apiGet<BalanceResult>("/api/domestic-stock/account/balance");
  } catch (error) {
    if (!(error instanceof ApiError) || error.statusCode !== 502 ||
        error.payload?.stale !== true || !error.payload.data) throw error;
    return error.payload as BalanceResult;
  }
}

export async function getBuyableAmount(
  stockCode: string,
  price: number = 0
): Promise<ApiResponse<BuyableInfo> & { stale?: boolean; stale_reason?: string }> {
  const query = price > 0 ? `?price=${price}` : "";
  try {
    return await apiGet<ApiResponse<BuyableInfo>>(`/api/domestic-stock/account/buyable/${stockCode}${query}`);
  } catch (error) {
    if (!(error instanceof ApiError) || error.statusCode !== 502 ||
        error.payload?.stale !== true || !error.payload.data) throw error;
    return error.payload as ApiResponse<BuyableInfo> & { stale?: boolean; stale_reason?: string };
  }
}
