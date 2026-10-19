/** Synthetic responses exercise the same display and replacement used by PortfolioPanel. */
import assert from "node:assert/strict";
import test from "node:test";

import type { PortfolioProjection } from "../../lib/api/pricing";
import { portfolioProjectionDisplay, projectionCostReason, projectionKey, replacePortfolioProjections } from "./projection-state";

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
  assert.deepEqual(portfolioProjectionDisplay(block), { projectedReturnPct: null, reason: "과세 유형 확인 필요" });
  assert.equal(portfolioProjectionDisplay(undefined).projectedReturnPct, null);
  assert.equal(portfolioProjectionDisplay({ ...block, reason: "quote_stale" }).reason, "시세 유효시간 경과 · 최신 시세 확인 필요");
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
  assert.equal(portfolioProjectionDisplay(state.projections[key]).reason, "과세 유형 확인 필요");
});

test("COST-FIX fund and unpublished commission reasons are explicit", () => {
  assert.equal(projectionCostReason("fund_tax_type_unavailable"), "과세 유형 확인 필요");
  assert.equal(projectionCostReason("fund_tax_type_and_commission_unavailable"), "과세 유형 확인 필요 · 수수료 공식 요율 미게시");
});

// All currently emitted holding-level reasons must stay useful without raw codes.
test("projection reasons are Korean, including KIS profile guidance and unknown codes", () => {
  const reasons: Record<string, string> = {
    instrument_master_missing: "종목 마스터에 없음",
    instrument_master_unavailable: "종목 마스터 조회 불가",
    instrument_master_ambiguous: "종목 마스터 분류 불명확",
    price_missing: "현재가 정보 없음",
    price_time_unknown: "가격 기준시각 확인 필요",
    quote_future: "가격 기준시각이 미래로 표시되어 확인 필요",
    quote_stale: "시세 유효시간 경과 · 최신 시세 확인 필요",
    purchase_unavailable: "매입가액 확인 필요",
    calculation_unavailable: "계산 입력 확인 필요",
    axis_state_missing: "선택 시장의 거래 상태 정보 없음",
    axis_state_unknown: "선택 시장의 거래 상태 확인 필요",
    kis_account_type_required: "설정에서 한투 계좌 유형(뱅키스 등) 지정 시 계산",
    new_server_reason: "계산 근거 미확인",
  };
  for (const [code, text] of Object.entries(reasons)) assert.equal(projectionCostReason(code), text);
});
