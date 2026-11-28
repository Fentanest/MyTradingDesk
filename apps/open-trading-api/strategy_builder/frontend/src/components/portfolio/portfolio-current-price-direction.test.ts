import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import { portfolioHoldingColorClasses } from "./projection-state";

test("N14 J purchase profit but intraday decline colors only current price down", () => {
  assert.deepEqual(portfolioHoldingColorClasses({
    quoteChange: -2, serverDirection: "up", grossProfitLoss: "120", displayedReturnPct: "12",
  }), {
    currentPrice: "ds-down", evaluation: "ds-up", grossProfitLoss: "ds-up", displayedReturn: "ds-up",
  });
});
test("N14 J purchase loss but intraday rise colors only current price up", () => {
  assert.deepEqual(portfolioHoldingColorClasses({
    quoteChange: 3, serverDirection: "down", grossProfitLoss: "-80", displayedReturnPct: "-8",
  }), {
    currentPrice: "ds-up", evaluation: "ds-down", grossProfitLoss: "ds-down", displayedReturn: "ds-down",
  });
});

test("N14 J unknown direction is neutral while other purchase-basis colors remain unchanged", () => {
  assert.deepEqual(portfolioHoldingColorClasses({
    quoteChange: null, serverDirection: "unknown", grossProfitLoss: "25", displayedReturnPct: "-0.5",
  }), {
    currentPrice: "", evaluation: "ds-up", grossProfitLoss: "ds-up", displayedReturn: "ds-down",
  });
});
