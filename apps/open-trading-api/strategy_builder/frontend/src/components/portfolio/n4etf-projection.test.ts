/** Synthetic responses exercise the same display and replacement used by PortfolioPanel. */
import assert from "node:assert/strict";
import test from "node:test";

import type { PortfolioProjection } from "../../lib/api/pricing";
import { portfolioProjectionDisplay, projectionCostDisplay, projectionCostReason, projectionKey, projectionNeedsAccountType, projectionPriceLabel, replacePortfolioProjections } from "./projection-state";

const block: PortfolioProjection["projections"][number] = {
  market: "kr", symbol: "069500", projection_price: "11000", currency: "KRW",
  status: "unavailable", reason: "etf_tax_evidence_unavailable",
  projected_after_cost_return_pct: null, conservative_venue_assumption: false, components: [],
};
const response = (revision: string, projections: PortfolioProjection["projections"]): PortfolioProjection => ({
  calculated_at: "2026-09-09T01:00:00Z", projection_as_of: "2026-09-09T01:00:00Z",
  pricing_revision: revision, projections,
});

test("N4 ETF display shows Korean reason and keeps unavailable return null", () => {
  assert.deepEqual(portfolioProjectionDisplay(block), { projectedReturnPct: null, reason: "과세 미확인" });
  assert.equal(portfolioProjectionDisplay(undefined).projectedReturnPct, null);
  assert.equal(portfolioProjectionDisplay({ ...block, reason: "quote_stale" }).reason, "시세 오래됨");
  assert.equal(portfolioProjectionDisplay({ ...block, projected_after_cost_return_pct: "0" }).projectedReturnPct, 0);
});

test("N4 policy revision replacement discards previous available rows and keeps accounts separate", () => {
  const a = "account-A", b = "account-B", key = projectionKey(a, "kr", "069500");
  let state = replacePortfolioProjections([a, b], [
    response("old-a", [{ ...block, status: "available", reason: undefined, projected_after_cost_return_pct: "9.967000" }, { ...block, symbol: "old-row" }]),
    response("old-b", [{ ...block, status: "available", projected_after_cost_return_pct: "5.000000" }]),
  ]);
  assert.equal(portfolioProjectionDisplay(state.projections[key]).projectedReturnPct, 9.967);
  state = replacePortfolioProjections([a, b], [response("new-a", [block]), response("new-b", [])]);
  assert.equal(state.pricingRevision, "new-b");
  assert.deepEqual(Object.keys(state.projections), [key]);
  assert.equal(state.projections[projectionKey(a, "kr", "old-row")], undefined);
  assert.equal(state.projections[projectionKey(b, "kr", "069500")], undefined);
  assert.equal(portfolioProjectionDisplay(state.projections[key]).projectedReturnPct, null);
  assert.equal(portfolioProjectionDisplay(state.projections[key]).reason, "과세 미확인");
});

test("COST-FIX fund and unpublished commission reasons are explicit", () => {
  assert.equal(projectionCostReason("fund_tax_type_unavailable"), "과세 미확인");
  assert.equal(projectionCostReason("fund_tax_type_and_commission_unavailable"), "과세 미확인 · 수수료 미확인");
});

// All currently emitted holding-level reasons must stay useful without raw codes.
test("projection reasons are Korean, including KIS profile guidance and unknown codes", () => {
  const reasons: Record<string, string> = {
    instrument_master_missing: "종목 정보 없음",
    instrument_master_unavailable: "종목 정보 조회 실패",
    instrument_master_ambiguous: "종목 분류 불명확",
    price_missing: "현재가 없음",
    price_time_unknown: "가격 시각 미확인",
    quote_future: "가격 시각 오류",
    quote_stale: "시세 오래됨",
    purchase_unavailable: "매입가액 미확인",
    calculation_unavailable: "계산 불가",
    axis_state_missing: "거래 상태 미확인",
    axis_state_unknown: "거래 상태 미확인",
    kis_account_type_required: "계좌 요율 유형 미지정",
    commission_only_tax_unavailable: "과세 미확인",
    new_server_reason: "계산 불가",
  };
  for (const [code, text] of Object.entries(reasons)) assert.equal(projectionCostReason(code), text);
});

// SW-P22 server rows: KIS/Kiwoom ETF keeps the commission while the fund tax is unknown.
test("SW-P5 cost cell shows the commission amount, 과세 미확인 and never a complete total for a partial row", () => {
  const metric = (amount: string | null, status: "available" | "partial" | "unavailable") => ({ amount, status, as_of: "2026-10-20T06:30:00Z", basis: "liquidation_cost" });
  const etf = { ...block, broker: "kis", status: "partial", reason: "fund_tax_type_unavailable", liquidation_cost: metric(null, "partial"),
    components: [{ component_id: "broker_commission", amount: "1500", currency: "KRW", status: "available", source: "default" as const }, { component_id: "kr_fund_tax", amount: null, currency: "KRW", status: "unavailable", source: null }] };
  assert.deepEqual(projectionCostDisplay(etf), { amount: null, state: "partial", parts: ["매매 수수료 1,500원", "과세 미확인"] });
  assert.equal(projectionCostReason(etf.reason), "과세 미확인");
  const stock = { ...block, status: "available", reason: undefined, projected_after_cost_return_pct: "-41.93", liquidation_cost: metric("21450", "available"),
    components: [{ component_id: "broker_commission", amount: "450", currency: "KRW", status: "available", source: "default" as const }, { component_id: "kr_securities_transaction_tax", amount: "21000", currency: "KRW", status: "available", source: "default" as const }] };
  assert.deepEqual(projectionCostDisplay(stock), { amount: "21,450원", state: "available", parts: ["매매 수수료 450원", "증권거래세 21,000원"] });
  assert.equal(projectionCostDisplay(undefined).state, "pending");
  assert.equal(projectionNeedsAccountType("kis_account_type_required"), true);
  assert.equal(projectionNeedsAccountType("fund_tax_type_unavailable"), false);
});

test("SW-P5 price label names the price kind with KST time, never feed/cache words or exchange-local time", () => {
  const us = { ...block, market: "us", currency: "USD" };
  assert.equal(projectionPriceLabel({ ...us, source: "feed_snapshot", quoted_at: "2026-10-20T15:32:40Z" }), "마지막 체결 · 10/21 00:32 KST");
  assert.equal(projectionPriceLabel({ ...us, source: "daily_close", price_date: "2026-10-20" }), "종가 · 10/20");
  assert.equal(projectionPriceLabel({ ...us, source: "holding_snapshot", observed_at: "2026-10-20T14:00:00Z", price_date: "2026-10-20" }), "잔고 조회 가격 · 10/20 23:00 KST");
  assert.equal(projectionPriceLabel({ ...us, source: "unavailable" }), "");
  for (const source of ["feed_snapshot", "daily_close", "holding_snapshot"]) assert.doesNotMatch(projectionPriceLabel({ ...us, source, quoted_at: "2026-10-20T15:32:40Z", price_date: "2026-10-20" }), /피드|캐시|공식 일봉|추정/);
});
