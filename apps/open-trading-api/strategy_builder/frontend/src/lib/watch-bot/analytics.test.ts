import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";

import { buildWatchBotAnalyticsReport, watchBotCostStatusSummary, watchBotFillCostStatus, watchBotTotalReturnPct } from "@/lib/watch-bot/analytics";
import { formatSignedPercent } from "./format";
import type { WatchBotPersistedJob, WatchBotFill } from "@/types/watch-bot";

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

test("WTS #33: 체결별 비용 상태는 실제·추정·일부 미확인·미확인을 구분하고 정산 차이를 계산한다", () => {
  const base = { side: "BUY", quantity: 10, price: 100, amount: 1000, gross_amount: 1000,
    slippage_amount: 0, realized_pnl: null, timestamp: "2026-10-22T00:00:00Z" } as unknown as WatchBotFill;
  // 정산 전: 체결일 요율 추정치로 기록된 상태.
  const estimated = watchBotFillCostStatus({ ...base, fee_amount: 3, tax_amount: 0 });
  assert.equal(estimated.status, "estimated");
  assert.equal(estimated.label, "추정");
  assert.equal(estimated.settlementDiff, null); // no estimate total stored
  // 미확인: 수수료/세금을 확인하지 못함.
  const unconfirmed = watchBotFillCostStatus({ ...base, fee_amount: null, tax_amount: null });
  assert.equal(unconfirmed.status, "unconfirmed");
  assert.equal(unconfirmed.label, "비용 미확인");
  // 실제 정산: 추정 대비 차이를 남긴다.
  const settled = watchBotFillCostStatus({ ...base, side: "SELL", fee_amount: 5, tax_amount: 2,
    estimated_fee_amount: 3, estimated_tax_amount: 2, cost_settled: true });
  assert.equal(settled.status, "settled");
  assert.equal(settled.label, "실제 정산");
  assert.equal(settled.settlementDiff, 2);
  // 0주(취소·미체결) 행은 비용 상태도 건수도 아니다.
  const empty = watchBotFillCostStatus({ ...base, quantity: 0, fee_amount: null, tax_amount: null });
  assert.equal(empty.status, "none");
  assert.equal(empty.label, "—");
  assert.equal(empty.settlementDiff, null);
  // 매도 ETF: fund_tax 예상만 있으면 "세금 예상", 미확인이면 "일부 미확인".
  const withEstimate = watchBotFillCostStatus({ ...base, side: "SELL", fee_amount: 5, tax_amount: 2,
    fund_tax: { kind: "holding_period", estimate: 7 }, cost_settled: true });
  assert.equal(withEstimate.status, "settled_with_estimate");
  assert.equal(withEstimate.label, "실제 정산 · 세금 예상");
  const partial = watchBotFillCostStatus({ ...base, side: "SELL", fee_amount: 5, tax_amount: 2,
    fund_tax: { kind: "unknown" }, cost_settled: true });
  assert.equal(partial.status, "partial_unconfirmed");
  assert.equal(partial.label, "실제 정산 · 일부 미확인");
});

test("WTS #33: 0주 체결은 집계에서 빠지고 ETF 세금 일부 미확인은 실제/미확인으로 이중 집계하지 않는다", () => {
  const fill = (side: string, over: Record<string, unknown> = {}) => ({
    side, quantity: 1, price: 100, amount: 100, gross_amount: 100, fee_amount: 5, tax_amount: 2,
    cost_settled: true, slippage_amount: 0, realized_pnl: null, timestamp: "2026-10-22T00:00:00Z", ...over,
  });
  const job = {
    config: { stocks: [] }, stocks: [], symbol_curves: {}, benchmark_curves: {}, equity_curve: [],
    performance: { initial_capital: 1000 },
    fills: [
      // 정산됐지만 ETF 세금이 미확인 → 일부 미확인(실제 아님).
      fill("SELL", { fund_tax: { kind: "unknown" } }),
      // 0주 취소/미체결 행.
      fill("BUY", { quantity: 0, fee_amount: null, tax_amount: null, cost_settled: false }),
    ],
  } as unknown as WatchBotPersistedJob;
  const other = buildWatchBotAnalyticsReport(job).metrics.other;
  assert.equal(other.settledFills, 0);
  assert.equal(other.estimatedFills, 0);
  assert.equal(other.partialUnconfirmedFills, 1);
  assert.equal(other.costUnconfirmedFills, 1); // 기존 계약(AU-W-COST-F1) 유지
  assert.equal(
    watchBotCostStatusSummary(other, (value) => `${value}원`),
    "일부 미확인 1건(세금 합계 제외)",
  );
  assert.doesNotMatch(watchBotCostStatusSummary(other, (value) => `${value}원`), /·\s*미확인 1건\(합계 제외\)/);
});

test("WTS #33: 요약은 실제·추정 건수를 세고 압축 체결의 누적 상한이 남으면 미확인 0건이어도 표시한다", () => {
  const fill = (side: string, fee: number | null, settled = false) => ({
    side, quantity: 1, price: 100, amount: 100, gross_amount: 100, fee_amount: fee, tax_amount: 0,
    cost_settled: settled, slippage_amount: 0, realized_pnl: null, timestamp: "2026-10-22T00:00:00Z",
  });
  const job = {
    config: { stocks: [] }, stocks: [{ code: "005930", strategy_cost_reserve: 49 }], symbol_curves: {}, benchmark_curves: {}, equity_curve: [],
    performance: { initial_capital: 1000 },
    fills: [fill("BUY", 1, true), fill("BUY", 1)],
  } as unknown as WatchBotPersistedJob;
  const other = buildWatchBotAnalyticsReport(job).metrics.other;
  assert.equal(other.settledFills, 1);
  assert.equal(other.estimatedFills, 1);
  assert.equal(other.costUnconfirmedFills, 0);
  assert.equal(
    watchBotCostStatusSummary(other, (value) => `${value}원`),
    "실제 1건 · 추정 1건 · 누적 미확인 상한 최대 49원",
  );
  assert.equal(
    watchBotCostStatusSummary({ settledFills: 0, estimatedFills: 0, costUnconfirmedFills: 0, partialUnconfirmedFills: 0, costUnconfirmedReserve: 49 }, (value) => `${value}원`),
    "누적 미확인 상한 최대 49원",
  );
});
