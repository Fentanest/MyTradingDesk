/**
 * PortfolioPanel consumes complete projection batches and server policy revisions.
 * Merging old rows across policy changes and coercing absent returns to zero are
 * rejected. Raw tax fields are not calculation inputs or page display metadata.
 */
import type { PortfolioProjection } from "../../lib/api/pricing";
import { decimalDirection } from "./native-display";

type Projection = PortfolioProjection["projections"][number];

export function projectionKey(accountRef: string, market: string, symbol: string): string {
  return `${accountRef}:${market}:${symbol}`;
}

export function replacePortfolioProjections(accountRefs: readonly string[], responses: readonly PortfolioProjection[]) {
  const projections: Record<string, Projection> = {};
  let pricingRevision = "";
  responses.forEach((response, index) => {
    pricingRevision = response.pricing_revision;
    for (const projection of response.projections) {
      projections[projectionKey(accountRefs[index], projection.market, projection.symbol)] = projection;
    }
  });
  return { pricingRevision, projections };
}

export function portfolioProjectionDisplay(projection: Projection | undefined) {
  const value = projection?.projected_after_cost_return_pct;
  const reason = projection?.reason ?? "projection_pending";
  return {
    projectedReturnPct: value != null && value !== "" && Number.isFinite(Number(value)) ? Number(value) : null,
    reason: projectionCostReason(reason),
  };
}

export function projectionCostReason(reason?: string): string {
  switch (reason) {
    case "etf_tax_evidence_unavailable": // Older responses during rollout.
    case "fund_tax_type_unavailable": return "과세 유형 확인 필요";
    case "fund_tax_type_and_commission_unavailable": return "과세 유형 확인 필요 · 수수료 공식 요율 미게시";
    case "kis_account_type_required": return "설정에서 한투 계좌 유형(뱅키스 등) 지정 시 계산";
    case "component_unavailable": return "비용 미확정 · 공식 요율 또는 적용 근거 미확인";
    case "incomplete_venue_pair": return "거래소별 수수료 근거 미확인";
    case "fx_unavailable": return "환전 비용 미확정 · 적용 요율 미확인";
    case "instrument_master_missing": return "종목 마스터에 없음";
    case "instrument_master_unavailable": return "종목 마스터 조회 불가";
    case "instrument_master_ambiguous": return "종목 마스터 분류 불명확";
    case "instrument_unclassified":
    case "classification_unavailable": return "종목 분류 확인 필요";
    case "time_budget_exhausted": return "계산 시간 초과로 미확정";
    case "projection_pending": return "비용 계산 대기";
    case "price_missing": return "현재가 정보 없음";
    case "price_time_unknown": return "가격 기준시각 확인 필요";
    case "quote_future": return "가격 기준시각이 미래로 표시되어 확인 필요";
    case "quote_stale": return "시세 유효시간 경과 · 최신 시세 확인 필요";
    case "purchase_unavailable": return "매입가액 확인 필요";
    case "calculation_unavailable": return "계산 입력 확인 필요";
    case "axis_state_missing": return "선택 시장의 거래 상태 정보 없음";
    case "axis_state_unknown": return "선택 시장의 거래 상태 확인 필요";
    default: return "계산 근거 미확인";
  }
}

export type DayChangeDirection = "up" | "down" | "flat" | "unknown";

export function normalizedDayChangeDirection(change: number | null | undefined): DayChangeDirection {
  if (change == null || !Number.isFinite(change)) return "unknown";
  if (change > 0) return "up";
  if (change < 0) return "down";
  return "flat";
}

export function dayChangeDirectionClass(direction: DayChangeDirection | string | null | undefined): string {
  if (direction === "up") return "ds-up";
  if (direction === "down") return "ds-down";
  if (direction === "flat") return "ds-flat";
  return "";
}

/** Only the current-price cell consumes day direction. Gross/evaluation and
 * return cells retain their purchase-basis sign contract. */
export function portfolioHoldingColorClasses(input: {
  quoteChange: number | null | undefined;
  serverDirection: DayChangeDirection | string | null | undefined;
  grossProfitLoss: string | null | undefined;
  displayedReturnPct: string | null | undefined;
}) {
  const quoteDirection = normalizedDayChangeDirection(input.quoteChange);
  return {
    currentPrice: dayChangeDirectionClass(quoteDirection === "unknown" ? input.serverDirection : quoteDirection),
    evaluation: decimalDirection(input.grossProfitLoss),
    grossProfitLoss: decimalDirection(input.grossProfitLoss),
    displayedReturn: decimalDirection(input.displayedReturnPct),
  };
}

export function projectionEstimateLabel(projection: Projection | undefined, locale: "kr" | "us"): string {
  if (!projection || projection.source === "unavailable") return "";
  const source = projection.source === "daily_close" ? "공식 일봉"
    : projection.source === "holding_snapshot" ? "잔고 캐시" : "피드";
  if (projection.source === "daily_close") {
    return `추정 · 종가 (${projection.price_date || "거래일 미상"}) · ${source}`;
  }
  let when = projection.price_date || "시각 미상";
  if (projection.quoted_at) {
    when = new Intl.DateTimeFormat("ko-KR", {
      timeZone: locale === "kr" ? "Asia/Seoul" : "America/New_York",
      hour: "2-digit", minute: "2-digit", second: "2-digit", hourCycle: "h23",
    }).format(new Date(projection.quoted_at));
  }
  return `추정 · 마지막 체결 (${when}) · ${source}`;
}
