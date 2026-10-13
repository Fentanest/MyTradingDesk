import type { TradingAgentsAlphaQuotaResponse } from "@/lib/api/trading-agents";
import { formatNumber } from "@/generated/frontend-shared/utils/desk-format";

/** Alpha Vantage 데이터 조회 횟수이며 분석 실행 횟수와 같지 않다. */
export function alphaQuotaNotice(quota: TradingAgentsAlphaQuotaResponse | null): string {
  if (!quota) return "분석 데이터 조회 잔여 확인 중";
  if (quota.rate_limit_detected_at) return "분석 데이터 조회 한도 도달";
  return `분석 데이터 조회 잔여 약 ${formatNumber(quota.estimated_remaining)}/25회`;
}
