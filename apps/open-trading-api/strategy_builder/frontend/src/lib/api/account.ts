/**
 * Account API
 */

import { apiGet, apiGetSharedExecution, type ApiResponse } from "./client";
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

export async function getBalance(): Promise<ApiResponse<Balance>> {
  return apiGet<ApiResponse<Balance>>("/api/domestic-stock/account/balance");
}

export async function getBuyableAmount(
  stockCode: string,
  price: number = 0
): Promise<ApiResponse<BuyableInfo> & { stale?: boolean; stale_reason?: string }> {
  const query = price > 0 ? `?price=${price}` : "";
  return apiGet<ApiResponse<BuyableInfo>>(`/api/domestic-stock/account/buyable/${stockCode}${query}`);
}
