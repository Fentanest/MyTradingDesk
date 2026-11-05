import assert from "node:assert/strict";
import test from "node:test";
import { planChartRequest } from "./chart-request";

test("first and previous-page requests preserve market inputs and explicit bounds", () => {
  for (const market of ["kr", "us"] as const) {
    const first = planChartRequest({ market, timeframe: "60m", limit: 20_000 });
    assert.equal(first.limit, market === "kr" ? 12 : 20_000);
    assert.equal(planChartRequest({ market, timeframe: "3m", limit: 3000 }).limit, 3000);
    const page = planChartRequest({ market, timeframe: "60m", limit: 2000,
      before: Date.parse("2026-11-02T01:00:00Z") / 1000, tradingDate: "2026-11-02" });
    assert.deepEqual(page, { minute: true, limit: 2000,
      range: { from: "2026-10-31", to: "2026-11-02", days: 2 } });
  }
  const boundary = Date.parse("2026-11-02T01:00:00Z") / 1000;
  assert.equal(planChartRequest({ market: "us", timeframe: "1m", limit: 2000, before: boundary }).range?.to, "2026-11-01");
  assert.equal(planChartRequest({ market: "kr", timeframe: "1m", limit: 2000, before: boundary }).range?.to, "2026-11-02");
});
