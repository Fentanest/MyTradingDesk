import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import type { WatchBotDashboardData } from "@/types/watch-bot";
import {
  computeJobRiskMetrics,
  computeWorkspaceRisk,
  riskSourceLabel,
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

test("P4-F1: 미확인 금액은 이전 성과·0으로 대체하지 않고 확인된 0을 유지한다", () => {
  const dashboard = {
    currency: "KRW",
    account: { total_equity: null, eval_amount: null, available_cash: null },
    performance: { current_equity: 100, position_value: 80, cash_balance: 20 },
    jobs: [],
    stocks: [],
  } as unknown as WatchBotDashboardData;
  const unknown = computeWorkspaceRisk(dashboard).exposure;
  assert.equal(unknown.equity, null);
  assert.equal(unknown.position, null);
  assert.equal(unknown.cash, null);
  assert.equal(unknown.exposurePct, null);
  assert.equal(unknown.concentrationPct, null);

  dashboard.account = { ...dashboard.account, total_equity: 0, eval_amount: 0, available_cash: 0 };
  const empty = computeWorkspaceRisk(dashboard).exposure;
  assert.equal(empty.equity, 0);
  assert.equal(empty.position, 0);
  assert.equal(empty.cash, 0);
  assert.equal(empty.exposurePct, null); // A confirmed zero denominator has no percentage.
  assert.equal(empty.concentrationPct, null);

  dashboard.account = { ...dashboard.account, total_equity: 100, eval_amount: 0, available_cash: 0 };
  const zero = computeWorkspaceRisk(dashboard).exposure;
  assert.equal(zero.equity, 100);
  assert.equal(zero.position, 0);
  assert.equal(zero.cash, 0);
  assert.equal(zero.exposurePct, 0);
  assert.equal(zero.concentrationPct, 0);

  dashboard.account.eval_amount = null;
  assert.equal(computeWorkspaceRisk(dashboard).exposure.exposurePct, null);
});

test("WTS #140 R5b D540: 서버 유효 정책(YAML 단독·병합)이 작업 한도보다 우선하고 출처가 붙는다", () => {
  const perf = {
    current_equity: 88,
    cash_balance: 10,
    day_start_equity: 100,
    peak_equity: 100,
  };
  const effective = {
    allow_overnight: true,
    daily_loss_limit_pct: 5,
    max_drawdown_limit_pct: 30,
    max_open_positions: 2,
    min_cash_reserve_pct: 20,
    sources: {
      daily_loss_limit_pct: "merged_conservative",
      max_drawdown_limit_pct: "risk",
      max_open_positions: "request",
      min_cash_reserve_pct: "risk",
    },
  };
  // 작업 한도는 비었거나 더 느슨 — 서버 유효값이 이겨야 한다.
  const metrics = computeJobRiskMetrics(
    "j",
    { daily_loss_limit_pct: 10, max_drawdown_limit_pct: null },
    perf,
    2,
    undefined,
    undefined,
    effective,
  );
  const by = Object.fromEntries(metrics.map((m) => [m.key, m]));
  assert.equal(by["j:daily"].limit, 5);
  assert.equal(by["j:daily"].severity, "trip");
  assert.equal(by["j:daily"].source, "merged_conservative");
  assert.equal(by["j:dd"].limit, 30);
  assert.equal(by["j:dd"].source, "risk");
  assert.equal(by["j:concurrent"].limit, 2);
  // 현금 11.4% < 유보 20% → 투입 88.6% / 한도 80% → 트립
  assert.equal(by["j:cash-reserve"].limit, 80);
  assert.equal(by["j:cash-reserve"].severity, "trip");
  // 유효 정책이 없으면 작업 값만 쓴다.
  assert.deepEqual(
    computeJobRiskMetrics("j", { daily_loss_limit_pct: 10 }, perf, 0).map((m) => m.limit),
    [10],
  );
  assert.deepEqual(
    [riskSourceLabel("risk"), riskSourceLabel("position_sizing"), riskSourceLabel("request"), riskSourceLabel("merged_conservative"), riskSourceLabel("default")],
    ["전략 YAML", "전략 YAML", "작업 설정", "보수적 병합", "기본값"],
  );
});
