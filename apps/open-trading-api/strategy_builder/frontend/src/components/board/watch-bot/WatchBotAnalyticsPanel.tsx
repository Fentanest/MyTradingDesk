"use client";

import { formatWatchBotTime as formatDateTime, watchBotStatusLabel } from "./workspace-display";

import { useMemo, useState } from "react";
import {
  buildWatchBotAnalyticsReport,
  watchBotCostStatusSummary,
  watchBotFillCostStatus,
  WATCH_BOT_ANALYTICS_COLORS,
  type WatchBotAnalyticsChartPoint,
} from "@/lib/watch-bot/analytics";
import {
  formatCount,
  formatMoney,
  formatPercent,
  formatSignedMoney,
  formatSignedPercent,
} from "@/lib/watch-bot/format";
import type { WatchBotPersistedJob } from "@/types/watch-bot";

const MAX_SYMBOL_OVERLAYS = 8;

function nullable(value: number | null, suffix = ""): string {
  return value == null || Number.isNaN(value)
    ? "—"
    : `${value.toFixed(2)}${suffix}`;
}

function pathFor(
  points: WatchBotAnalyticsChartPoint[],
  key: string,
  width: number,
  height: number,
): string {
  const values = points.map((point) =>
    typeof point[key] === "number" ? (point[key] as number) : null,
  );
  const finite = values.filter(
    (value): value is number => value != null && Number.isFinite(value),
  );
  if (finite.length < 2) return "";
  const min = Math.min(...finite);
  const max = Math.max(...finite);
  const span = Math.max(max - min, Math.abs(max) * 0.001, 1);
  let started = false;
  return values
    .map((value, index) => {
      if (value == null) return "";
      const x = points.length < 2 ? 0 : (index / (points.length - 1)) * width;
      const y = height - ((value - min) / span) * height;
      const command = started ? "L" : "M";
      started = true;
      return `${command}${x.toFixed(2)},${y.toFixed(2)}`;
    })
    .filter(Boolean)
    .join(" ");
}

function Metric({ label, value }: { label: string; value: string }) {
  return (
    <div className="ds-stat">
      <span className="ds-stat-label">{label}</span>
      <strong className="ds-data-md">{value}</strong>
    </div>
  );
}

export function WatchBotAnalyticsPanel({ job }: { job: WatchBotPersistedJob }) {
  const report = useMemo(() => buildWatchBotAnalyticsReport(job), [job]);
  const [selectedSymbols, setSelectedSymbols] = useState<string[]>(() =>
    report.symbolSeries
      .slice(0, Math.min(3, MAX_SYMBOL_OVERLAYS))
      .map((series) => series.symbol),
  );
  const selected = report.symbolSeries.filter((series) =>
    selectedSymbols.includes(series.symbol),
  );
  const toggle = (symbol: string) =>
    setSelectedSymbols((current) => {
      if (current.includes(symbol))
        return current.filter((item) => item !== symbol);
      return current.length >= MAX_SYMBOL_OVERLAYS
        ? current
        : [...current, symbol];
    });
  const hasReconciliation = job.fills.some(
    (fill) => fill.reconciliation_status || fill.reconciled_at,
  );
  // WTS #33: fill count per cost state, shown next to the money totals.
  const costStateText = watchBotCostStatusSummary(report.metrics.other, (value) =>
    formatMoney(value, job.currency),
  );

  return (
    <div className="ds-stack">
      <div className="ds-grid-4">
        <Metric
          label="누적 수익률"
          value={formatSignedPercent(report.metrics.basic.totalReturnPct)}
        />
        <Metric
          label="연환산 수익률"
          value={formatSignedPercent(
            report.metrics.basic.annualReturnPct,
            "—",
          )}
        />
        <Metric
          label="최대 낙폭"
          value={formatPercent(report.metrics.basic.maxDrawdownPct, {
            emptyLabel: "—",
          })}
        />
        <Metric
          label="순손익"
          value={formatSignedMoney(report.metrics.basic.netProfit, job.currency)}
        />
      </div>

      <div className="ds-card">
        <div className="ds-card-head">
          <div>
            <strong>자산 · 벤치마크 · 종목 오버레이</strong>
            <p className="ds-caption">
              종목은 최대 {MAX_SYMBOL_OVERLAYS}개까지 동시에 비교합니다.
            </p>
          </div>
          <span className="ds-badge ds-badge--muted">
            {report.metrics.benchmark.sourceLabel}
          </span>
        </div>
        <div className="ds-row" style={{ flexWrap: "wrap", marginBottom: 8 }}>
          {report.symbolSeries.map((series) => (
            <label
              key={series.symbol}
              className="ds-row ds-caption"
              style={{ gap: 4 }}
            >
              <input
                type="checkbox"
                checked={selectedSymbols.includes(series.symbol)}
                disabled={
                  !selectedSymbols.includes(series.symbol) &&
                  selectedSymbols.length >= MAX_SYMBOL_OVERLAYS
                }
                onChange={() => toggle(series.symbol)}
              />
              <span style={{ color: series.color }}>●</span>
              {series.label}{" "}
              {formatSignedPercent(series.latestReturnPct, "—")}
            </label>
          ))}
        </div>
        {report.chartPoints.length < 2 ? (
          <div className="ds-empty">자산곡선 표본이 부족합니다.</div>
        ) : (
          <svg
            viewBox="0 0 1000 300"
            preserveAspectRatio="none"
            style={{ width: "100%", height: 300 }}
            aria-label="워치봇 자산곡선"
          >
            <path
              d={pathFor(report.chartPoints, "equity", 1000, 250)}
              fill="none"
              stroke={WATCH_BOT_ANALYTICS_COLORS.strategy}
              strokeWidth="2.4"
              vectorEffect="non-scaling-stroke"
            />
            <path
              d={pathFor(report.chartPoints, "benchmarkComposite", 1000, 250)}
              fill="none"
              stroke={WATCH_BOT_ANALYTICS_COLORS.benchmark}
              strokeWidth="1.6"
              strokeDasharray="6 4"
              vectorEffect="non-scaling-stroke"
            />
            {selected.map((series) => (
              <path
                key={series.symbol}
                d={pathFor(report.chartPoints, series.dataKey, 1000, 250)}
                fill="none"
                stroke={series.color}
                strokeWidth="1.2"
                opacity=".82"
                vectorEffect="non-scaling-stroke"
              />
            ))}
            <path
              d={`${pathFor(report.chartPoints, "drawdown", 1000, 50)}`}
              transform="translate(0 250)"
              fill="none"
              stroke={WATCH_BOT_ANALYTICS_COLORS.drawdown}
              strokeWidth="1.6"
              vectorEffect="non-scaling-stroke"
            />
          </svg>
        )}
        <div className="ds-row ds-caption" style={{ flexWrap: "wrap" }}>
          <span style={{ color: WATCH_BOT_ANALYTICS_COLORS.strategy }}>
            ● 전략 자산
          </span>
          <span style={{ color: WATCH_BOT_ANALYTICS_COLORS.benchmark }}>
            ┄ 벤치마크
          </span>
          <span style={{ color: WATCH_BOT_ANALYTICS_COLORS.drawdown }}>
            ● 낙폭
          </span>
        </div>
      </div>

      <div className="ds-grid-3">
        <div className="ds-card">
          <strong>위험조정 성과</strong>
          <div className="ds-grid-2" style={{ marginTop: 10 }}>
            <Metric
              label="샤프 지수"
              value={nullable(report.metrics.risk.sharpe)}
            />
            <Metric
              label="소르티노 지수"
              value={nullable(report.metrics.risk.sortino)}
            />
            <Metric
              label="칼마 지수"
              value={nullable(report.metrics.risk.calmar)}
            />
            <Metric
              label="연환산 변동성"
              value={nullable(report.metrics.volatility.annualStdDevPct, "%")}
            />
          </div>
        </div>
        <div className="ds-card">
          <strong>벤치마크 상대성과</strong>
          <div className="ds-grid-2" style={{ marginTop: 10 }}>
            <Metric
              label="벤치마크"
              value={formatSignedPercent(
                report.metrics.benchmark.benchmarkReturnPct,
                "—",
              )}
            />
            <Metric
              label="초과수익률"
              value={nullable(report.metrics.benchmark.alpha, "%")}
            />
            <Metric
              label="시장 민감도"
              value={nullable(report.metrics.benchmark.beta)}
            />
            <Metric
              label="정보비율"
              value={nullable(report.metrics.benchmark.informationRatio)}
            />
            <Metric
              label="추적오차"
              value={nullable(report.metrics.benchmark.trackingErrorPct, "%")}
            />
            <Metric
              label="트레이너 지수"
              value={nullable(report.metrics.benchmark.treynorRatio)}
            />
          </div>
        </div>
        <div className="ds-card">
          <strong>거래 품질</strong>
          <div className="ds-grid-2" style={{ marginTop: 10 }}>
            <Metric
              label="종결 거래"
              value={formatCount(report.metrics.trading.closedTrades)}
            />
            <Metric
              label="승률"
              value={formatPercent(report.metrics.trading.winRatePct, {
                emptyLabel: "—",
              })}
            />
            <Metric
              label="평균 이익"
              value={formatSignedPercent(
                report.metrics.trading.avgWinPct,
                "—",
              )}
            />
            <Metric
              label="평균 손실"
              value={formatSignedPercent(
                report.metrics.trading.avgLossPct,
                "—",
              )}
            />
            <Metric
              label="손익비"
              value={nullable(report.metrics.trading.profitFactor)}
            />
            <Metric
              label="기대값"
              value={formatSignedPercent(
                report.metrics.trading.expectancyPct,
                "—",
              )}
            />
          </div>
        </div>
      </div>

      <div className="ds-card ds-card--flush">
        <div className="ds-card-head">
          <div>
            <strong>체결 · 비용 · 증권사 내역 확인</strong>
            <p className="ds-caption">
              수수료 {formatMoney(report.metrics.other.totalFees, job.currency)} · 세금{" "}
              {formatMoney(report.metrics.other.totalTaxes, job.currency)}
              {report.metrics.other.totalTaxEstimate > 0
                ? ` (예상 ${formatMoney(report.metrics.other.totalTaxEstimate, job.currency)} 포함)`
                : ""}
              {costStateText ? ` · ${costStateText}` : ""}{" "}
              · 슬리피지{" "}
              {formatMoney(report.metrics.other.totalSlippage, job.currency)} · 회전율{" "}
              {formatPercent(report.metrics.other.portfolioTurnoverPct, {
                emptyLabel: "—",
              })}
            </p>
          </div>
          <span className="ds-badge ds-badge--muted">
            대사 {hasReconciliation ? "응답 있음" : "미제공"}
          </span>
        </div>
        <div className="ds-table-scroll" style={{ maxHeight: 360 }}>
          <table className="ds-table">
            <thead>
              <tr>
                <th>시각</th>
                <th>종목</th>
                <th>방향</th>
                <th className="ds-t-right">수량</th>
                <th className="ds-t-right">체결가</th>
                <th className="ds-t-right">실현손익</th>
                <th className="ds-t-right">비용</th>
                <th>주문 / 내역 확인</th>
              </tr>
            </thead>
            <tbody>
              {job.fills.length === 0 ? (
                <tr>
                  <td colSpan={8} className="ds-empty">
                    체결 기록이 없습니다.
                  </td>
                </tr>
              ) : (
                job.fills.map((fill) => {
                  const cost = watchBotFillCostStatus(fill);
                  return (
                  <tr key={fill.id}>
                    <td>{formatDateTime(fill.timestamp)}</td>
                    <td>
                      {fill.stock_name} · {fill.stock_code}
                    </td>
                    <td>
                      <span
                        className={`ds-badge ds-direction-info ${fill.side === "BUY" ? "ds-badge--up" : "ds-badge--down"}`}
                      >
                        {fill.side === "BUY" ? "매수" : "매도"}
                      </span>
                    </td>
                    <td className="ds-t-right">{formatCount(fill.quantity)}</td>
                    <td className="ds-t-right">{formatMoney(fill.price, job.currency)}</td>
                    <td className="ds-t-right">
                      {formatSignedMoney(fill.realized_pnl, job.currency)}
                    </td>
                    <td className="ds-t-right">
                      {cost.status === "none" ? (
                        <span className="ds-muted">—</span>
                      ) : (
                        <>
                          <span
                            className={`ds-badge ${cost.status === "unconfirmed" ? "ds-badge--muted" : "ds-badge--solid"}`}
                          >
                            {cost.label}
                          </span>
                          {cost.settlementDiff != null && cost.settlementDiff !== 0 ? (
                            <div className="ds-caption">
                              추정 대비{" "}
                              {formatSignedMoney(cost.settlementDiff, job.currency)}
                            </div>
                          ) : null}
                        </>
                      )}
                    </td>
                    <td>
                      {fill.order_id ?? "—"}
                      <div className="ds-caption">
                        {watchBotStatusLabel(fill.reconciliation_status)}
                        {fill.reconciled_at
                          ? ` · ${formatDateTime(fill.reconciled_at)}`
                          : ""}
                      </div>
                    </td>
                  </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>
      </div>
    </div>
  );
}
