import assert from "node:assert/strict";
import test from "node:test";
import type { WatchBotDashboardData } from "@/types/watch-bot";
import {
  computeJobRiskMetrics,
  computeWorkspaceRisk,
  severityOf,
  trippedMetricKeys,
} from "./risk";

test("리스크 임계값은 70%부터 경고, 100%부터 트립이다", () => {
  assert.equal(severityOf(0.69), "ok");
  assert.equal(severityOf(0.7), "warn");
  assert.equal(severityOf(0.99), "warn");
  assert.equal(severityOf(1), "trip");
});

test("잡 서킷 지표는 일일손실·드로다운·연속손절·동시보유를 같은 규칙으로 계산한다", () => {
  const metrics = computeJobRiskMetrics(
    "job-1",
    {
      daily_loss_limit_pct: 10,
      max_drawdown_limit_pct: 20,
      consecutive_loss_limit: 3,
      max_concurrent_positions: 4,
    },
    {
      current_equity: 88,
      day_start_equity: 100,
      peak_equity: 110,
      consecutive_losses: 2,
    },
    4,
  );

  assert.deepEqual(
    metrics.map((metric) => [metric.key, metric.severity]),
    [
      ["job-1:daily", "trip"],
      ["job-1:dd", "trip"],
      ["job-1:streak", "ok"],
      ["job-1:concurrent", "trip"],
    ],
  );
});

test("워크스페이스 노출·집중도와 신규 트립 dedupe 키가 대시보드에서 파생된다", () => {
  const dashboard = {
    user_id: "risk-test",
    mode: "paper",
    workspace_kind: "dry-run",
    kill_switch: false,
    settings: {},
    account: {
      total_equity: 1_000_000,
      eval_amount: 500_000,
      available_cash: 500_000,
    },
    performance: { current_equity: 1_000_000 },
    jobs: [
      {
        id: "trip-job",
        name: "트립 작업",
        enabled: true,
        daily_loss_limit_pct: 10,
        performance: {
          current_equity: 88,
          day_start_equity: 100,
        },
      },
      {
        id: "warn-job",
        name: "주의 작업",
        enabled: true,
        consecutive_loss_limit: 4,
        performance: {
          current_equity: 100,
          consecutive_losses: 3,
        },
      },
    ],
    stocks: [
      {
        job_id: "trip-job",
        holding_qty: 10,
        last_price: 20_000,
      },
    ],
  } as unknown as WatchBotDashboardData;

  const risk = computeWorkspaceRisk(dashboard);
  assert.equal(risk.exposure.exposurePct, 50);
  assert.equal(risk.exposure.concentrationPct, 20);
  assert.equal(risk.exposure.holdings, 1);
  assert.equal(risk.tripped, 1);
  assert.equal(risk.warned, 1);
  assert.deepEqual([...trippedMetricKeys(risk)], ["trip-job:daily"]);
});
