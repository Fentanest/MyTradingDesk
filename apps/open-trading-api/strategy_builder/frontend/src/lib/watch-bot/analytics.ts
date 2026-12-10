import type {
  WatchBotEquityPoint,
  WatchBotFill,
  WatchBotPersistedJob,
} from "@/types/watch-bot";
import { PNL_DOWN_HEX, PNL_UP_HEX } from "./pnl";
import { WATCH_BOT_ANALYTICS_COLORS as CHART_TOKENS } from "@/generated/frontend-shared/design/tokens";

export type WatchBotAnalyticsChartPoint = {
  timestamp: string;
  equity: number;
  drawdown: number;
  benchmarkComposite: number | null;
  [key: string]: string | number | null;
};

export type WatchBotAnalyticsSymbolSeries = {
  symbol: string;
  name: string;
  label: string;
  dataKey: string;
  priceDataKey: string;
  color: string;
  latestReturnPct: number | null;
  basePrice: number | null;
};

export type WatchBotAnalyticsBenchmarkSeries = {
  label: string;
  dataKey: string;
  priceDataKey: string;
  color: string;
  latestReturnPct: number | null;
};

export interface WatchBotAnalyticsReport {
  chartPoints: WatchBotAnalyticsChartPoint[];
  symbolSeries: WatchBotAnalyticsSymbolSeries[];
  benchmarkSeries: WatchBotAnalyticsBenchmarkSeries[];
  metrics: {
    basic: {
      totalReturnPct: number | null;
      annualReturnPct: number | null;
      maxDrawdownPct: number;
      currentEquity: number;
      netProfit: number;
    };
    risk: {
      sharpe: number | null;
      sortino: number | null;
      calmar: number | null;
    };
    benchmark: {
      sourceLabel: string;
      benchmarkReturnPct: number | null;
      alpha: number | null;
      beta: number | null;
      informationRatio: number | null;
      trackingErrorPct: number | null;
      treynorRatio: number | null;
    };
    volatility: {
      annualStdDevPct: number | null;
      annualVariance: number | null;
    };
    trading: {
      closedTrades: number;
      winRatePct: number | null;
      avgWinPct: number | null;
      avgLossPct: number | null;
      profitLossRatio: number | null;
      profitFactor: number | null;
      expectancyPct: number | null;
    };
    other: {
      totalFees: number;
      totalTaxes: number;
      /** totalTaxes 중 예상 세액(국내 ETF 보유기간 과세, 정산 전). */
      totalTaxEstimate: number;
      /** 체결은 있는데 수수료·매도 세금을 확인하지 못한 건수(합계에서 빠져 있음). */
      costUnconfirmedFills: number;
      /** WTS #33: 증권사 정산으로 확인된 체결 건수(settled | settled_with_estimate). */
      settledFills: number;
      /** WTS #33: 체결일 요율 추정치로 표시 중인 체결 건수. */
      estimatedFills: number;
      /** WTS #33: 정산됐지만 ETF 세금만 아직 추정/미확인인 건수(위 costUnconfirmedFills에 포함). */
      partialUnconfirmedFills: number;
      /** 그 미확인 비용의 보수적 상한 합(코어 장부 strategy_cost_reserve). */
      costUnconfirmedReserve: number;
      totalSlippage: number;
      portfolioTurnoverPct: number | null;
      drawdownRecoveryPoints: number | null;
    };
  };
}

/**
 * WTS #33: one line of the cost table header naming how many fills are settled,
 * estimated, partially/fully unknown, and the account-wide unknown-cost
 * reserve. The reserve is separate: a compacted past fill can leave it while
 * the shown fill count has no unknown rows.
 */
export function watchBotCostStatusSummary(
  other: {
    settledFills: number;
    estimatedFills: number;
    costUnconfirmedFills: number;
    partialUnconfirmedFills: number;
    costUnconfirmedReserve: number;
  },
  formatReserve: (value: number) => string,
): string {
  // costUnconfirmedFills includes the partially unconfirmed (settled ETF with an
  // unknown fund tax); subtract it so neither state is counted twice.
  const pureUnconfirmed = Math.max(
    0,
    other.costUnconfirmedFills - other.partialUnconfirmedFills,
  );
  const parts = [
    other.settledFills > 0 ? `실제 ${other.settledFills}건` : "",
    other.estimatedFills > 0 ? `추정 ${other.estimatedFills}건` : "",
    other.partialUnconfirmedFills > 0
      ? `일부 미확인 ${other.partialUnconfirmedFills}건(세금 합계 제외)`
      : "",
    pureUnconfirmed > 0 ? `미확인 ${pureUnconfirmed}건(합계 제외)` : "",
  ].filter(Boolean);
  if (other.costUnconfirmedReserve > 0) {
    parts.push(`누적 미확인 상한 최대 ${formatReserve(other.costUnconfirmedReserve)}`);
  }
  return parts.join(" · ");
}

export const WATCH_BOT_ANALYTICS_COLORS = {
  ...CHART_TOKENS,
  drawdown: PNL_DOWN_HEX,
  buys: PNL_UP_HEX,
  sells: PNL_DOWN_HEX,
} as const;

function safeNumber(value: unknown): number | null {
  return typeof value === "number" && !Number.isNaN(value) ? value : null;
}

/** WTS #33: how a fill's cost is known — broker settlement, estimate, or unknown. */
export type WatchBotFillCostStatusKind =
  | "settled"
  | "settled_with_estimate"
  | "partial_unconfirmed"
  | "estimated"
  | "unconfirmed"
  | "none";

export interface WatchBotFillCostStatus {
  status: WatchBotFillCostStatusKind;
  /** Short Korean status for the fill row. */
  label: string;
  /** actual settled total - trade-date estimate total; null unless both exist. */
  settlementDiff: number | null;
}

/**
 * WTS #33: one shared cost state for the analytics and stock fill tables.
 * A broker settlement is "실제 정산", but a KR ETF sell whose fund tax is only
 * estimated (or still unknown) says so. Without a settlement the amounts are
 * a trade-date estimate ("추정") or not resolved at all ("비용 미확인").
 */
export function watchBotFillCostStatus(fill: WatchBotFill): WatchBotFillCostStatus {
  const isSell = fill.side.toUpperCase() === "SELL";
  const quantity = fill.quantity || 0;
  const fundTax = fill.fund_tax ?? null;
  const fundTaxEstimate = isSell ? fundTax?.estimate ?? null : null;
  const fundTaxUnconfirmed = isSell && fundTax != null && fundTax.estimate == null;
  const feeKnown = fill.fee_amount != null;
  const taxKnown = !isSell || fill.tax_amount != null;
  const settled = fill.cost_settled === true && feeKnown && taxKnown;
  const estimatedFee = fill.estimated_fee_amount ?? null;
  // A buy has no sell tax; its fee estimate alone is enough to compare.
  const estimatedTax = fill.estimated_tax_amount ?? (isSell ? null : 0);
  const settledTotal =
    settled && fill.fee_amount != null
      ? fill.fee_amount + (fill.tax_amount ?? 0)
      : null;
  const estimatedTotal =
    estimatedFee != null && estimatedTax != null
      ? estimatedFee + estimatedTax
      : null;
  const settlementDiff =
    settledTotal != null && estimatedTotal != null
      ? settledTotal - estimatedTotal
      : null;
  if (quantity === 0) {
    // No quantity was filled (cancelled/unfilled): no cost state to claim.
    return { status: "none", label: "—", settlementDiff: null };
  }
  if (settled) {
    if (fundTaxUnconfirmed) {
      return { status: "partial_unconfirmed", label: "실제 정산 · 일부 미확인", settlementDiff };
    }
    if (fundTaxEstimate != null) {
      return { status: "settled_with_estimate", label: "실제 정산 · 세금 예상", settlementDiff };
    }
    return { status: "settled", label: "실제 정산", settlementDiff };
  }
  if (feeKnown && taxKnown && !fundTaxUnconfirmed) {
    return { status: "estimated", label: "추정", settlementDiff };
  }
  return { status: "unconfirmed", label: "비용 미확인", settlementDiff };
}

function parseTime(value: string): number | null {
  const parsed = new Date(value).getTime();
  return Number.isFinite(parsed) ? parsed : null;
}

function mean(values: number[]): number | null {
  return values.length
    ? values.reduce((sum, value) => sum + value, 0) / values.length
    : null;
}

function variance(values: number[]): number | null {
  if (values.length < 2) return null;
  const average = mean(values);
  return average == null
    ? null
    : values.reduce((sum, value) => sum + (value - average) ** 2, 0) /
        (values.length - 1);
}

function stddev(values: number[]): number | null {
  const next = variance(values);
  return next == null ? null : Math.sqrt(next);
}

function covariance(a: number[], b: number[]): number | null {
  if (a.length < 2 || a.length !== b.length) return null;
  const meanA = mean(a);
  const meanB = mean(b);
  if (meanA == null || meanB == null) return null;
  return (
    a.reduce(
      (total, value, index) => total + (value - meanA) * (b[index] - meanB),
      0,
    ) /
    (a.length - 1)
  );
}

function annualizationFactor(points: WatchBotEquityPoint[]): number {
  if (points.length < 2) return 252;
  const first = parseTime(points[0].timestamp);
  const last = parseTime(points[points.length - 1].timestamp);
  if (first == null || last == null || last <= first) return 252;
  const elapsedDays = (last - first) / 86_400_000;
  return elapsedDays > 0
    ? Math.max(1, (points.length - 1) * (365 / elapsedDays))
    : 252;
}

function computeCagr(
  initial: number,
  current: number,
  points: WatchBotEquityPoint[],
): number | null {
  if (initial <= 0 || current <= 0 || points.length < 2) return null;
  const first = parseTime(points[0].timestamp);
  const last = parseTime(points[points.length - 1].timestamp);
  if (first == null || last == null || last <= first) return null;
  const years = (last - first) / (86_400_000 * 365);
  return years > 0 ? (Math.pow(current / initial, 1 / years) - 1) * 100 : null;
}

function percentChange(
  previous: number | null,
  current: number | null,
): number | null {
  return previous == null || current == null || previous === 0
    ? null
    : (current - previous) / previous;
}

/** 저장된 측정값(0 포함)은 보존하고, 표본 없는 자산 대체값으로 수익률을 만들지 않는다. */
export function watchBotTotalReturnPct(
  job: Pick<WatchBotPersistedJob, "performance" | "equity_curve">,
): number | null {
  if (job.performance.total_return_pct != null) return job.performance.total_return_pct;
  if (!job.equity_curve.length) return null;
  const curve = [...job.equity_curve].sort(
    (left, right) => (parseTime(left.timestamp) || 0) - (parseTime(right.timestamp) || 0),
  );
  const initialCapital = Math.max(job.performance.initial_capital || curve[0]?.equity || 0, 1);
  const currentEquity = curve.at(-1)?.equity || job.performance.current_equity || initialCapital;
  return ((currentEquity - initialCapital) / initialCapital) * 100;
}

/** 기존 WatchBotAnalytics의 계산식을 UI와 분리한 순수 리포트 빌더. */
export function buildWatchBotAnalyticsReport(
  job: WatchBotPersistedJob,
): WatchBotAnalyticsReport {
  const orderedCurve = [...job.equity_curve].sort(
    (left, right) =>
      (parseTime(left.timestamp) || 0) - (parseTime(right.timestamp) || 0),
  );
  const initialCapital = Math.max(
    job.performance.initial_capital || orderedCurve[0]?.equity || 0,
    1,
  );
  const configStocks = new Map(
    (job.config.stocks || []).map((stock) => [stock.code.toUpperCase(), stock]),
  );
  const runtimeStocks = new Map(
    (job.stocks || []).map((stock) => [stock.code.toUpperCase(), stock]),
  );

  const symbolEntries = Object.entries(job.symbol_curves || {}).map(
    ([symbol, curve], index) => {
      const normalized = symbol.toUpperCase();
      const runtime = runtimeStocks.get(normalized);
      const config = configStocks.get(normalized);
      const name = runtime?.name?.trim() || config?.name?.trim() || symbol;
      const points = Object.entries(curve || {})
        .map(([timestamp, value]) => ({ timestamp, value }))
        .sort(
          (a, b) =>
            (parseTime(a.timestamp) || 0) - (parseTime(b.timestamp) || 0),
        );
      const first = points[0]?.value ?? null;
      const last = points.at(-1)?.value ?? null;
      return {
        symbol,
        name,
        label: name === symbol ? name : `${name} (${symbol})`,
        dataKey: `symbol_${index}`,
        priceDataKey: `symbol_price_${index}`,
        color:
          WATCH_BOT_ANALYTICS_COLORS.symbols[
            index % WATCH_BOT_ANALYTICS_COLORS.symbols.length
          ],
        latestReturnPct:
          first != null && last != null && first > 0
            ? ((last - first) / first) * 100
            : null,
        basePrice:
          runtime?.curve_base_price && runtime.curve_base_price > 0
            ? runtime.curve_base_price
            : null,
        points,
      };
    },
  );

  const benchmarkEntries = Object.entries(job.benchmark_curves || {}).map(
    ([label, curve], index) => {
      const points = Object.entries(curve || {})
        .map(([timestamp, value]) => ({ timestamp, value }))
        .sort(
          (a, b) =>
            (parseTime(a.timestamp) || 0) - (parseTime(b.timestamp) || 0),
        );
      const first = points[0]?.value ?? null;
      const last = points.at(-1)?.value ?? null;
      const normalized = label.toUpperCase();
      return {
        label,
        dataKey: `benchmark_${index}`,
        priceDataKey: `benchmark_price_${index}`,
        color:
          normalized === "KOSPI"
            ? WATCH_BOT_ANALYTICS_COLORS.benchmark
            : normalized === "KOSDAQ"
              ? WATCH_BOT_ANALYTICS_COLORS.benchmarkAlt
              : WATCH_BOT_ANALYTICS_COLORS.benchmarkFallback,
        latestReturnPct:
          first != null && last != null && first > 0
            ? ((last - first) / first) * 100
            : null,
        points,
      };
    },
  );

  const chartPoints: WatchBotAnalyticsChartPoint[] = orderedCurve.map(
    (point) => ({
      timestamp: point.timestamp,
      equity: point.equity,
      drawdown: point.drawdown_pct,
      benchmarkComposite: null,
    }),
  );

  for (const series of symbolEntries) {
    let cursor = 0;
    let lastSeen: number | null = null;
    for (const point of chartPoints) {
      while (
        cursor < series.points.length &&
        (parseTime(series.points[cursor].timestamp) || 0) <=
          (parseTime(point.timestamp) || 0)
      ) {
        lastSeen = series.points[cursor].value;
        cursor += 1;
      }
      point[series.dataKey] = lastSeen;
      point[series.priceDataKey] =
        lastSeen != null && series.basePrice != null
          ? (lastSeen / initialCapital) * series.basePrice
          : null;
    }
  }

  for (const series of benchmarkEntries) {
    let cursor = 0;
    let lastSeen: number | null = null;
    const basePrice = series.points[0]?.value ?? null;
    for (const point of chartPoints) {
      while (
        cursor < series.points.length &&
        (parseTime(series.points[cursor].timestamp) || 0) <=
          (parseTime(point.timestamp) || 0)
      ) {
        lastSeen = series.points[cursor].value;
        cursor += 1;
      }
      point[series.priceDataKey] = lastSeen;
      point[series.dataKey] =
        lastSeen != null && basePrice != null && basePrice > 0
          ? (lastSeen / basePrice) * initialCapital
          : null;
    }
  }

  for (const point of chartPoints) {
    const benchmarkValues = benchmarkEntries
      .map((series) => safeNumber(point[series.dataKey]))
      .filter((value): value is number => value != null);
    const fallbackValues = symbolEntries
      .map((series) => safeNumber(point[series.dataKey]))
      .filter((value): value is number => value != null);
    const values = benchmarkValues.length ? benchmarkValues : fallbackValues;
    point.benchmarkComposite = values.length
      ? values.reduce((sum, value) => sum + value, 0) / values.length
      : null;
  }

  const equityReturns: number[] = [];
  const benchmarkReturns: number[] = [];
  const excessReturns: number[] = [];
  for (let index = 1; index < chartPoints.length; index += 1) {
    const previous = chartPoints[index - 1];
    const current = chartPoints[index];
    const equityReturn = percentChange(previous.equity, current.equity);
    const benchmarkReturn = percentChange(
      safeNumber(previous.benchmarkComposite),
      safeNumber(current.benchmarkComposite),
    );
    if (equityReturn != null) equityReturns.push(equityReturn);
    if (benchmarkReturn != null) benchmarkReturns.push(benchmarkReturn);
    if (equityReturn != null && benchmarkReturn != null)
      excessReturns.push(equityReturn - benchmarkReturn);
  }

  const annualFactor = annualizationFactor(orderedCurve);
  const meanReturn = mean(equityReturns);
  const returnStdDev = stddev(equityReturns);
  const downsideStdDev = stddev(equityReturns.filter((value) => value < 0));
  const annualStdDev =
    returnStdDev == null ? null : returnStdDev * Math.sqrt(annualFactor) * 100;
  const sharpe =
    meanReturn != null && returnStdDev != null && returnStdDev > 0
      ? (meanReturn / returnStdDev) * Math.sqrt(annualFactor)
      : null;
  const sortino =
    meanReturn != null && downsideStdDev != null && downsideStdDev > 0
      ? (meanReturn / downsideStdDev) * Math.sqrt(annualFactor)
      : null;
  const currentEquity =
    orderedCurve.at(-1)?.equity ||
    job.performance.current_equity ||
    initialCapital;
  const totalReturnPct = watchBotTotalReturnPct(job);
  const maxDrawdownPct = Math.abs(
    job.performance.max_drawdown_pct != null
      ? job.performance.max_drawdown_pct
      : Math.min(...orderedCurve.map((point) => point.drawdown_pct), 0),
  );
  const annualReturnPct = computeCagr(
    initialCapital,
    currentEquity,
    orderedCurve,
  );

  const benchmarkStart = chartPoints[0]?.benchmarkComposite;
  const benchmarkEnd = chartPoints.at(-1)?.benchmarkComposite;
  const benchmarkReturnPct =
    benchmarkStart != null && benchmarkEnd != null && benchmarkStart > 0
      ? ((benchmarkEnd - benchmarkStart) / benchmarkStart) * 100
      : null;
  const benchmarkAnnualReturnPct =
    benchmarkStart != null && benchmarkEnd != null
      ? computeCagr(benchmarkStart, benchmarkEnd, orderedCurve)
      : null;
  const betaBase = variance(benchmarkReturns);
  const beta =
    betaBase != null && betaBase > 0
      ? (covariance(
          equityReturns.slice(-benchmarkReturns.length),
          benchmarkReturns,
        ) || 0) / betaBase
      : null;
  const alpha =
    annualReturnPct != null && benchmarkAnnualReturnPct != null && beta != null
      ? annualReturnPct - beta * benchmarkAnnualReturnPct
      : null;
  const trackingError = stddev(excessReturns);
  const informationRatio =
    trackingError != null && trackingError > 0
      ? ((mean(excessReturns) || 0) / trackingError) * Math.sqrt(annualFactor)
      : null;

  const closedFills = job.fills.filter(
    (fill) =>
      fill.side === "SELL" &&
      fill.realized_pnl != null &&
      !Number.isNaN(fill.realized_pnl),
  );
  const wins = closedFills.filter((fill) => (fill.realized_pnl || 0) > 0);
  const losses = closedFills.filter((fill) => (fill.realized_pnl || 0) < 0);
  const tradeReturn = (fill: (typeof closedFills)[number]): number | null => {
    const base = fill.gross_amount || fill.amount || 0;
    return base > 0 ? ((fill.realized_pnl || 0) / base) * 100 : null;
  };
  const avgWinPct = mean(
    wins.map(tradeReturn).filter((value): value is number => value != null),
  );
  const avgLossPct = mean(
    losses.map(tradeReturn).filter((value): value is number => value != null),
  );
  const totalWins = wins.reduce(
    (sum, fill) => sum + (fill.realized_pnl || 0),
    0,
  );
  const totalLosses = Math.abs(
    losses.reduce((sum, fill) => sum + Math.min(fill.realized_pnl || 0, 0), 0),
  );
  const winRatePct = closedFills.length
    ? (wins.length / closedFills.length) * 100
    : null;
  const profitLossRatio =
    avgWinPct != null && avgLossPct != null && avgLossPct !== 0
      ? Math.abs(avgWinPct / avgLossPct)
      : null;
  const expectancyPct =
    winRatePct != null && avgWinPct != null && avgLossPct != null
      ? (winRatePct / 100) * avgWinPct + (1 - winRatePct / 100) * avgLossPct
      : null;
  const totalFees = job.fills.reduce(
    (sum, fill) => sum + (fill.fee_amount || 0),
    0,
  );
  const isSell = (fill: WatchBotFill) => fill.side.toUpperCase() === "SELL";
  const totalTaxEstimate = job.fills.reduce(
    (sum, fill) => sum + (isSell(fill) ? fill.fund_tax?.estimate || 0 : 0),
    0,
  );
  const totalTaxes =
    job.fills.reduce((sum, fill) => sum + (fill.tax_amount || 0), 0) +
    totalTaxEstimate;
  const costUnconfirmedFills = job.fills.filter(
    (fill) =>
      (fill.quantity || 0) > 0 &&
      (fill.fee_amount == null ||
        (isSell(fill) &&
          (fill.tax_amount == null ||
            (fill.fund_tax != null && fill.fund_tax.estimate == null)))),
  ).length;
  const totalSlippage = job.fills.reduce(
    (sum, fill) => sum + (fill.slippage_amount || 0),
    0,
  );
  // WTS #33: fill count per cost state. A settled fill whose ETF fund tax is
  // only estimated is still settled; one whose fund tax is unknown is counted
  // separately so the summary never names it both settled and unknown.
  const costStatuses = job.fills.map((fill) => watchBotFillCostStatus(fill).status);
  const settledFills = costStatuses.filter(
    (status) => status === "settled" || status === "settled_with_estimate",
  ).length;
  const estimatedFills = costStatuses.filter(
    (status) => status === "estimated",
  ).length;
  const partialUnconfirmedFills = costStatuses.filter(
    (status) => status === "partial_unconfirmed",
  ).length;
  const averageEquity = mean(orderedCurve.map((point) => point.equity));
  const grossTurnover = job.fills.reduce(
    (sum, fill) => sum + (fill.gross_amount || fill.amount || 0),
    0,
  );

  let drawdownRecoveryPoints: number | null = null;
  let troughIndex = -1;
  let troughDrawdown = 0;
  for (let index = 0; index < orderedCurve.length; index += 1) {
    if (orderedCurve[index].drawdown_pct < troughDrawdown) {
      troughDrawdown = orderedCurve[index].drawdown_pct;
      troughIndex = index;
    }
  }
  if (troughIndex >= 0) {
    const targetPeak = Math.max(
      ...orderedCurve.slice(0, troughIndex + 1).map((point) => point.equity),
    );
    const recoveryIndex = orderedCurve.findIndex(
      (point, index) => index > troughIndex && point.equity >= targetPeak,
    );
    drawdownRecoveryPoints =
      recoveryIndex >= 0 ? recoveryIndex - troughIndex : null;
  }

  return {
    chartPoints,
    symbolSeries: symbolEntries.map((series) => ({
      symbol: series.symbol,
      name: series.name,
      label: series.label,
      dataKey: series.dataKey,
      priceDataKey: series.priceDataKey,
      color: series.color,
      latestReturnPct: series.latestReturnPct,
      basePrice: series.basePrice,
    })),
    benchmarkSeries: benchmarkEntries.map((series) => ({
      label: series.label,
      dataKey: series.dataKey,
      priceDataKey: series.priceDataKey,
      color: series.color,
      latestReturnPct: series.latestReturnPct,
    })),
    metrics: {
      basic: {
        totalReturnPct,
        annualReturnPct,
        maxDrawdownPct,
        currentEquity,
        netProfit: currentEquity - initialCapital,
      },
      risk: {
        sharpe,
        sortino,
        calmar:
          annualReturnPct != null && maxDrawdownPct > 0
            ? annualReturnPct / maxDrawdownPct
            : null,
      },
      benchmark: {
        sourceLabel: benchmarkEntries.length
          ? benchmarkEntries.map((series) => series.label).join(" + ")
          : "감시 종목 묶음",
        benchmarkReturnPct,
        alpha,
        beta,
        informationRatio,
        trackingErrorPct:
          trackingError == null
            ? null
            : trackingError * Math.sqrt(annualFactor) * 100,
        treynorRatio:
          annualReturnPct != null && beta != null && beta !== 0
            ? annualReturnPct / beta
            : null,
      },
      volatility: {
        annualStdDevPct: annualStdDev,
        annualVariance: annualStdDev == null ? null : (annualStdDev / 100) ** 2,
      },
      trading: {
        closedTrades: closedFills.length,
        winRatePct,
        avgWinPct,
        avgLossPct,
        profitLossRatio,
        profitFactor: totalLosses > 0 ? totalWins / totalLosses : null,
        expectancyPct,
      },
      other: {
        totalFees,
        totalTaxes,
        totalTaxEstimate,
        costUnconfirmedFills,
        settledFills,
        estimatedFills,
        partialUnconfirmedFills,
        costUnconfirmedReserve: (job.stocks || []).reduce((sum, stock) => sum + (stock.strategy_cost_reserve || 0), 0),
        totalSlippage,
        portfolioTurnoverPct:
          averageEquity != null && averageEquity > 0
            ? (grossTurnover / averageEquity) * 100
            : null,
        drawdownRecoveryPoints,
      },
    },
  };
}
