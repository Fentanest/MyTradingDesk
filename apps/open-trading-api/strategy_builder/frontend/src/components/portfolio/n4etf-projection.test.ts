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
  assert.equal(portfolioProjectionDisplay({ ...block, reason: "quote_stale" }).reason, "quote_stale");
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
