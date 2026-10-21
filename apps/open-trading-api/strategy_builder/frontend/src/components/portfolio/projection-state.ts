/**
 * PortfolioPanel consumes complete projection batches and server policy revisions.
 * Merging old rows across policy changes and coercing absent returns to zero are
 * rejected. Raw tax fields are not calculation inputs or page display metadata.
 */
import type { PortfolioProjection } from "../../lib/api/pricing";
import { formatKstTimestamp } from "@/lib/markets/shared/desk-format";
import { pricingComponentLabel } from "../settings/pricing-display";
import { decimalDirection, decimalMoney } from "./native-display";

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
    case "fund_tax_type_unavailable":
    case "commission_only_tax_unavailable": return "과세 미확인";
    case "fund_tax_type_and_commission_unavailable": return "과세 미확인 · 수수료 미확인";
    case "kis_account_type_required": return "계좌 요율 유형 미지정";
    case "component_unavailable": return "비용 일부 미확인";
    case "incomplete_venue_pair": return "거래소별 수수료 미확인";
    case "fx_unavailable": return "환전 비용 미확인";
    case "instrument_master_missing": return "종목 정보 없음";
    case "instrument_master_unavailable": return "종목 정보 조회 실패";
    case "instrument_master_ambiguous": return "종목 분류 불명확";
    case "instrument_unclassified":
    case "classification_unavailable": return "종목 분류 미확인";
    case "time_budget_exhausted": return "계산 시간 초과";
    case "projection_pending": return "계산 중";
    case "price_missing": return "현재가 없음";
    case "price_time_unknown": return "가격 시각 미확인";
    case "quote_future": return "가격 시각 오류";
    case "quote_stale": return "시세 오래됨";
    case "purchase_unavailable": return "매입가액 미확인";
    case "calculation_unavailable": return "계산 불가";
    case "axis_state_missing":
    case "axis_state_unknown": return "거래 상태 미확인";
    default: return "계산 불가";
  }
}

/** Settings fixes this reason; the panel links to it. */
export function projectionNeedsAccountType(reason?: string): boolean {
  return reason === "kis_account_type_required";
}

const componentLabel = (id: string) => id === "kr_fund_tax" ? "과세" : id === "opaque_total" ? "증권사 산정 비용" : pricingComponentLabel(id);

/** Fee and tax amounts of one holding from the server components; never summed in the browser. */
export function projectionCostDisplay(projection: Projection | undefined): { amount: string | null; state: "available" | "partial" | "unavailable" | "pending"; parts: string[] } {
  if (!projection) return { amount: null, state: "pending", parts: [] };
  const parts = projection.components.map(component => component.amount != null
    ? `${componentLabel(component.component_id)} ${decimalMoney(component.amount, component.currency)}`
    : component.component_id === "kr_fund_tax" ? "과세 미확인" : `${componentLabel(component.component_id)} 미확인`);
  const cost = projection.liquidation_cost;
  if (cost?.status === "available" && cost.amount !== null) return { amount: decimalMoney(cost.amount, projection.currency), state: "available", parts };
  const partial = projection.status === "partial" || cost?.status === "partial";
  return { amount: cost?.amount != null ? decimalMoney(cost.amount, projection.currency) : null, state: partial ? "partial" : "unavailable", parts };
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

/** Price kind and its time in KST. No feed/cache/internal source names. */
export function projectionPriceLabel(projection: Projection | undefined): string {
  if (!projection || projection.source === "unavailable" || !projection.source) return "";
  const day = (date?: string) => date && /^\d{4}-\d{2}-\d{2}$/.test(date) ? `${Number(date.slice(5, 7))}/${Number(date.slice(8, 10))}` : "날짜 미확인";
  const at = (value?: string | null) => value ? formatKstTimestamp(value, { date: true }).replace(/^\d{4}-(\d{2})-(\d{2})/, (_, m: string, d: string) => `${Number(m)}/${Number(d)}`) : "";
  if (projection.source === "daily_close") return `종가 · ${day(projection.price_date)}`;
  if (projection.source === "daily_close_full") return `애프터 포함 종가 · ${day(projection.price_date)}`;
  if (projection.source === "holding_snapshot") return `잔고 조회 가격 · ${at(projection.observed_at) || day(projection.price_date)}`;
  return `마지막 체결 · ${at(projection.quoted_at) || day(projection.price_date)}`;
}
