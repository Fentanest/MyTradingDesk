import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import { buildWatchBotAnalyticsReport, watchBotTotalReturnPct } from "@/lib/watch-bot/analytics";
import { formatSignedPercent } from "./format";
import type { WatchBotPersistedJob } from "@/types/watch-bot";

test("표본 없는 누적 수익률은 미산출이고 측정된 0%와 기존 계산은 보존한다", () => {
  const job = {
    config: { stocks: [] }, stocks: [], symbol_curves: {}, benchmark_curves: {},
    equity_curve: [], fills: [], performance: { initial_capital: 1000, current_equity: 0 },
  } as unknown as WatchBotPersistedJob;
  const labels = () => [
    formatSignedPercent(watchBotTotalReturnPct(job)),
    formatSignedPercent(buildWatchBotAnalyticsReport(job).metrics.basic.totalReturnPct),
  ];
  assert.deepEqual(labels(), ["-", "-"]);
  job.performance.total_return_pct = 0;
  assert.deepEqual(labels(), ["0%", "0%"]);
  job.performance.total_return_pct = null;
  job.equity_curve = [
    { timestamp: "2026-11-09T01:00:00Z", equity: 1100, drawdown_pct: 0 },
    { timestamp: "2026-11-08T01:00:00Z", equity: 1000, drawdown_pct: 0 },
  ].map(point => ({ ...point, cash: 0, position_value: point.equity,
    realized_pnl: 0, unrealized_pnl: 0, total_pnl: point.equity - 1000, return_pct: 0 }));
  assert.deepEqual(labels(), ["+10%", "+10%"]);
});

test("AU-W-COST-F1: 비용 미확인 체결은 0 으로 합치지 않고 건수로 따로 센다", () => {
  const fill = (side: string, fee: number | null, tax: number | null) => ({
    side, quantity: 1, price: 100, amount: 100, gross_amount: 100, fee_amount: fee, tax_amount: tax,
    slippage_amount: 0, realized_pnl: null, timestamp: "2026-10-22T00:00:00Z",
  });
  const job = {
    config: { stocks: [] }, stocks: [{ code: "005930", strategy_cost_reserve: 49 }], symbol_curves: {}, benchmark_curves: {}, equity_curve: [],
    performance: { initial_capital: 1000 },
    fills: [
      fill("BUY", 1, 0), fill("SELL", 1, null), fill("SELL", null, null),
      // F4: ETF 예상 세액은 세금 합계에 들어가고, 예상 불가(미확인)는 건수로 센다.
      { ...fill("SELL", 1, 0), fund_tax: { kind: "holding_period", estimate: 7 } },
      { ...fill("SELL", 1, 0), fund_tax: { kind: "unknown" } },
    ],
  } as unknown as WatchBotPersistedJob;
  const other = buildWatchBotAnalyticsReport(job).metrics.other;
  assert.equal(other.totalFees, 4);
  assert.equal(other.totalTaxes, 7);
  assert.equal(other.totalTaxEstimate, 7);
  assert.equal(other.costUnconfirmedFills, 3);
  assert.equal(other.costUnconfirmedReserve, 49);
});
