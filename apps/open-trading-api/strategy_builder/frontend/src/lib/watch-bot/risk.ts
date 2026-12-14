// 테마 F1/F2 — watch-bot 리스크 계산(통합 대시보드 + 실시간 알림 공용).
// 기존 대시보드 응답(jobs·account·stocks)만으로 워크스페이스 노출과 작업별
// 서킷브레이커 여유를 산출한다. 추가 폴링/백엔드 호출 없음.

import type {
  WatchBotDashboardData,
  WatchBotEffectivePolicy,
  WatchBotJobSummary,
  WatchBotRiskPolicy,
  WatchBotRiskUsage,
} from "@/types/watch-bot";

export type RiskSeverity = "ok" | "warn" | "trip";

export interface RiskMetric {
  /** 안정적 식별자(작업+지표) — 알림 dedupe용. */
  key: string;
  label: string;
  value: number;
  limit: number;
  unit: string;
  /** 0~1+ — 한도 대비 소진율(1 이상이면 트립). */
  ratio: number;
  severity: RiskSeverity;
  /** D540 서버 유효 정책 출처(request·risk·merged_conservative 등) — 있으면 배지로 표시. */
  source?: string;
}

/** D540 출처 → 짧은 한국어 배지. 우선순위 판단 없이 서버가 준 출처만 옮긴다. */
export function riskSourceLabel(source: string | null | undefined): string | null {
  switch (source) {
    case "risk":
    case "position_sizing":
      return "전략 YAML";
    case "request":
      return "작업 설정";
    case "merged_conservative":
      return "보수적 병합";
    case "default":
      return "기본값";
    default:
      return null;
  }
}

export interface JobRisk {
  job: WatchBotJobSummary;
  holdings: number;
  metrics: RiskMetric[];
  worst: RiskSeverity;
}

export interface WorkspaceExposure {
  equity: number | null;
  position: number | null;
  cash: number | null;
  exposurePct: number | null;
  holdings: number;
  concentrationPct: number | null;
  worstDd: number;
}

export interface WorkspaceRisk {
  exposure: WorkspaceExposure;
  jobRisks: JobRisk[];
  tripped: number;
  warned: number;
}

export function severityOf(ratio: number): RiskSeverity {
  if (ratio >= 1) return "trip";
  if (ratio >= 0.7) return "warn";
  return "ok";
}

function worstSeverity(metrics: RiskMetric[]): RiskSeverity {
  if (metrics.some((m) => m.severity === "trip")) return "trip";
  if (metrics.some((m) => m.severity === "warn")) return "warn";
  return "ok";
}

function makeMetric(
  jobId: string,
  slug: string,
  label: string,
  value: number,
  limit: number,
  unit: string,
  source?: string,
): RiskMetric {
  const safeLimit = limit > 0 ? limit : 0;
  const ratio = safeLimit > 0 ? value / safeLimit : 0;
  return {
    key: `${jobId}:${slug}`,
    label,
    value,
    limit: safeLimit,
    unit,
    ratio,
    severity: severityOf(ratio),
    ...(source ? { source } : {}),
  };
}

const SEVERITY_ORDER: Record<RiskSeverity, number> = {
  trip: 0,
  warn: 1,
  ok: 2,
};

/** 잡 단위 서킷 한도 입력 — WatchBotJobSummary / WatchBotJobConfig 둘 다 구조적으로 만족. */
export interface JobCircuitLimits {
  daily_loss_limit_pct?: number | null;
  max_drawdown_limit_pct?: number | null;
  consecutive_loss_limit?: number | null;
  max_concurrent_positions?: number | null;
  min_cash_reserve_pct?: number | null;
}

/** 잡 단위 서킷 추적값 입력 — WatchBotPerformanceSummary 부분집합. */
export interface JobCircuitPerformance {
  current_equity: number;
  cash_balance?: number | null;
  cost_reserve?: number | null;
  day_start_equity?: number | null;
  peak_equity?: number | null;
  consecutive_losses?: number | null;
}

/**
 * 잡 1개의 서킷브레이커 여유 지표(S2 — 잡 상세 RiskStrip 공용).
 * 한도 미설정(0/null) 항목은 지표를 만들지 않는다. computeWorkspaceRisk 와 동일 계산.
 */
export function computeJobRiskMetrics(
  jobId: string,
  limits: JobCircuitLimits,
  perf: JobCircuitPerformance,
  holdings: number,
  policy?: WatchBotRiskPolicy,
  usage?: WatchBotRiskUsage,
  effective?: WatchBotEffectivePolicy | null,
): RiskMetric[] {
  const metrics: RiskMetric[] = [];
  // D540: 서버가 병합한 유효 한도를 우선한다(YAML 단독·보수적 병합 포함). 우선순위는 서버가 정한다.
  const eff = effective && !effective.error ? effective : null;
  const src = (key: string, effValue: number | null | undefined) =>
    eff && effValue != null ? eff.sources?.[key] : undefined;
  const dailyLimit = eff?.daily_loss_limit_pct ?? limits.daily_loss_limit_pct;
  const ddLimit = eff?.max_drawdown_limit_pct ?? limits.max_drawdown_limit_pct;
  const concurrentLimit =
    eff?.max_open_positions ?? limits.max_concurrent_positions;
  const reserveLimit = eff?.min_cash_reserve_pct ?? limits.min_cash_reserve_pct;
  // 코어 서킷과 같은 기준: 미확인 비용 상한을 뺀 평가금액(시작·고점도 같은 기준).
  const equity = perf.current_equity - (perf.cost_reserve ?? 0);

  if (dailyLimit && perf.day_start_equity) {
    const dayPnlPct =
      ((equity - perf.day_start_equity) / perf.day_start_equity) *
      100;
    metrics.push(
      makeMetric(
        jobId,
        "daily",
        "일일손실",
        Math.max(0, -dayPnlPct),
        dailyLimit,
        "%",
        src("daily_loss_limit_pct", eff?.daily_loss_limit_pct),
      ),
    );
  }
  if (
    ddLimit &&
    perf.peak_equity &&
    perf.peak_equity > 0
  ) {
    const ddPct =
      ((perf.peak_equity - equity) / perf.peak_equity) * 100;
    metrics.push(
      makeMetric(
        jobId,
        "dd",
        "드로다운",
        Math.max(0, ddPct),
        ddLimit,
        "%",
        src("max_drawdown_limit_pct", eff?.max_drawdown_limit_pct),
      ),
    );
  }
  if (limits.consecutive_loss_limit) {
    metrics.push(
      makeMetric(
        jobId,
        "streak",
        "연속손절",
        perf.consecutive_losses ?? 0,
        limits.consecutive_loss_limit,
        "회",
      ),
    );
  }
  if (concurrentLimit) {
    metrics.push(
      makeMetric(
        jobId,
        "concurrent",
        "동시보유",
        holdings,
        concurrentLimit,
        "종목",
        src("max_open_positions", eff?.max_open_positions),
      ),
    );
  }
  // 현금 유보: 투입 비중(100−현금%)이 투입 가능 한도(100−유보%)에 얼마나 찼는지. 1 이상이면 유보선 도달.
  if (
    reserveLimit != null &&
    reserveLimit > 0 &&
    reserveLimit < 100 &&
    perf.current_equity > 0 &&
    perf.cash_balance != null
  ) {
    const cashPct = (perf.cash_balance / perf.current_equity) * 100;
    metrics.push(
      makeMetric(
        jobId,
        "cash-reserve",
        "현금 유보",
        Math.max(0, 100 - cashPct),
        100 - reserveLimit,
        "%",
        src("min_cash_reserve_pct", eff?.min_cash_reserve_pct),
      ),
    );
  }

  if (policy && usage && usage.equity > 0) {
    const pct = (amount: number) => (amount / usage.equity) * 100;
    if (policy.max_account_gross_exposure_pct) {
      metrics.push(
        makeMetric(
          jobId,
          "account-gross",
          "계좌 총노출",
          pct(usage.gross_exposure),
          policy.max_account_gross_exposure_pct,
          "%",
        ),
      );
    }
    if (policy.max_account_net_exposure_pct) {
      metrics.push(
        makeMetric(
          jobId,
          "account-net",
          "계좌 순노출",
          pct(Math.abs(usage.net_exposure)),
          policy.max_account_net_exposure_pct,
          "%",
        ),
      );
    }
    if (policy.max_symbol_exposure_pct) {
      metrics.push(
        makeMetric(
          jobId,
          "symbol-max",
          "최대 종목 노출",
          pct(Math.max(0, ...Object.values(usage.symbol_exposure))),
          policy.max_symbol_exposure_pct,
          "%",
        ),
      );
    }
    if (policy.max_sector_exposure_pct) {
      metrics.push(
        makeMetric(
          jobId,
          "sector-max",
          "최대 업종 노출",
          pct(Math.max(0, ...Object.values(usage.sector_exposure))),
          policy.max_sector_exposure_pct,
          "%",
        ),
      );
    }
    if (policy.max_factor_exposure_pct) {
      metrics.push(
        makeMetric(
          jobId,
          "factor-max",
          "최대 요인 노출",
          pct(Math.max(0, ...Object.values(usage.factor_exposure))),
          policy.max_factor_exposure_pct,
          "%",
        ),
      );
    }
  }
  if (policy?.max_pair_correlation && usage?.max_observed_correlation != null) {
    metrics.push(
      makeMetric(
        jobId,
        "pair-correlation",
        "최대 종목 상관",
        usage.max_observed_correlation,
        policy.max_pair_correlation,
        "",
      ),
    );
  }
  if (
    policy?.rejection_rate_limit_pct &&
    usage &&
    usage.rejection_samples >= (policy.rejection_min_samples ?? 10)
  ) {
    metrics.push(
      makeMetric(
        jobId,
        "rejection-rate",
        "주문 거부·불명확률",
        usage.rejection_rate_pct ?? 0,
        policy.rejection_rate_limit_pct,
        "%",
      ),
    );
  }

  return metrics;
}

export function computeWorkspaceRisk(
  dashboard: WatchBotDashboardData,
): WorkspaceRisk {
  const { account, jobs, stocks } = dashboard;
  const aggregateAvailable = dashboard.currency !== "MIXED";

  const holdingsByJob = new Map<string, number>();
  for (const row of stocks) {
    const held = (row.holding_qty ?? 0) > 0 || (row.strategy_qty ?? 0) > 0;
    if (held)
      holdingsByJob.set(row.job_id, (holdingsByJob.get(row.job_id) ?? 0) + 1);
  }

  const jobRisks: JobRisk[] = jobs
    .map((job) => {
      const holdings = holdingsByJob.get(job.id) ?? 0;
      const metrics = computeJobRiskMetrics(
        job.id,
        job,
        job.performance,
        holdings,
        job.risk_policy,
        job.risk_usage,
        job.effective_policy,
      );
      return { job, holdings, metrics, worst: worstSeverity(metrics) };
    })
    .filter((entry) => entry.metrics.length > 0)
    .sort((a, b) => SEVERITY_ORDER[a.worst] - SEVERITY_ORDER[b.worst]);

  // KRW and USD values cannot share an exposure denominator. The backend marks
  // that workspace MIXED and deliberately sends no aggregate; job-level
  // percentage/count circuit metrics remain valid and are still shown.
  const equity = aggregateAvailable
    ? account.total_equity
    : null;
  const position = aggregateAvailable
    ? account.eval_amount
    : null;
  const cash = aggregateAvailable
    ? account.available_cash
    : null;
  const exposurePct =
    equity != null && position != null && equity > 0
      ? (position / equity) * 100
      : null;
  const heldRows = stocks.filter(
    (row) => (row.holding_qty ?? 0) > 0 || (row.strategy_qty ?? 0) > 0,
  );
  const largest = aggregateAvailable ? heldRows.reduce((max, row) => {
    const value =
      row.holding_qty != null
        ? (row.holding_qty ?? 0) * (row.last_price ?? 0)
        : 0;
    return Math.max(max, value);
  }, 0) : 0;
  const concentrationPct =
    equity != null && equity > 0 ? (largest / equity) * 100 : null;
  const worstDd = jobs.reduce(
    (max, job) => Math.max(max, job.performance.max_drawdown_pct ?? 0),
    0,
  );

  const exposure: WorkspaceExposure = {
    equity,
    position,
    cash,
    exposurePct,
    holdings: heldRows.length,
    concentrationPct,
    worstDd,
  };

  return {
    exposure,
    jobRisks,
    tripped: jobRisks.filter((j) => j.worst === "trip").length,
    warned: jobRisks.filter((j) => j.worst === "warn").length,
  };
}

/// 현재 트립 상태인 지표의 안정적 키 집합(F2 실시간 알림: 새 트립 감지용).
export function trippedMetricKeys(risk: WorkspaceRisk): Set<string> {
  const keys = new Set<string>();
  for (const jobRisk of risk.jobRisks) {
    for (const metric of jobRisk.metrics) {
      if (metric.severity === "trip") keys.add(metric.key);
    }
  }
  return keys;
}
