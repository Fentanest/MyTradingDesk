import assert from "node:assert/strict";
import test from "node:test";

import { buildWatchBotAnalyticsReport } from "@/lib/watch-bot/analytics";
import type { WatchBotPersistedJob } from "@/types/watch-bot";

test("AU-W-COST-F1: 비용 미확인 체결은 0 으로 합치지 않고 건수로 따로 센다", () => {
  const fill = (side: string, fee: number | null, tax: number | null) => ({
    side, quantity: 1, price: 100, amount: 100, gross_amount: 100, fee_amount: fee, tax_amount: tax,
    slippage_amount: 0, realized_pnl: null, timestamp: "2026-10-22T00:00:00Z",
  });
  const job = {
    config: { stocks: [] }, stocks: [{ code: "005930", strategy_cost_reserve: 49 }], symbol_curves: {}, benchmark_curves: {}, equity_curve: [],
    performance: { initial_capital: 1000 },
    fills: [fill("BUY", 1, 0), fill("SELL", 1, null), fill("SELL", null, null)],
  } as unknown as WatchBotPersistedJob;
  const other = buildWatchBotAnalyticsReport(job).metrics.other;
  assert.equal(other.totalFees, 2);
  assert.equal(other.costUnconfirmedFills, 2);
  assert.equal(other.costUnconfirmedReserve, 49);
});
