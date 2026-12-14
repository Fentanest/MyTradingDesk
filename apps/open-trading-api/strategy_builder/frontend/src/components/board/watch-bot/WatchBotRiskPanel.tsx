"use client";

import { Activity, AlertTriangle, ShieldCheck } from "@/generated/frontend-shared/ui/icons";
import { watchBotAccountMoney } from "./workspace-display";
import { riskSourceLabel } from "@/lib/watch-bot/risk";
import type {
  RiskMetric,
  RiskSeverity,
  WorkspaceRisk,
} from "@/lib/watch-bot/risk";

interface WatchBotRiskPanelProps {
  risk: WorkspaceRisk;
  currency: string;
}

const SEVERITY_COLOR: Record<RiskSeverity, string> = {
  ok: "var(--ds-success)",
  warn: "var(--ds-warning)",
  trip: "var(--ds-danger)",
};

function formatNumber(value: number): string {
  return value.toLocaleString("ko-KR", { maximumFractionDigits: 1 });
}

function RiskStat({
  label,
  value,
  detail,
  severity,
}: {
  label: string;
  value: string;
  detail: string;
  severity: RiskSeverity;
}) {
  return (
    <div className="ds-stat">
      <span className="ds-stat-label">{label}</span>
      <strong
        className="ds-data-lg"
        style={{ color: severity === "ok" ? undefined : SEVERITY_COLOR[severity] }}
      >
        {value}
      </strong>
      <span className="ds-caption">{detail}</span>
    </div>
  );
}

function RiskGauge({ metric }: { metric: RiskMetric }) {
  const consumedPct = Math.round(metric.ratio * 100);
  const remainingPct = Math.max(0, 100 - consumedPct);
  const width = `${Math.min(100, consumedPct)}%`;
  const color = SEVERITY_COLOR[metric.severity];
  return (
    <div aria-label={`${metric.label} 위험 한도 여유 ${remainingPct}%`}>
      <div className="ds-row" style={{ justifyContent: "space-between" }}>
        <span className="ds-caption">
          {metric.label}
          {riskSourceLabel(metric.source) ? (
            <span className="ds-badge ds-badge--muted" style={{ marginLeft: 6 }}>
              {riskSourceLabel(metric.source)}
            </span>
          ) : null}
        </span>
        <strong className="ds-data-sm" style={{ color }}>
          {formatNumber(metric.value)}/{formatNumber(metric.limit)}
          {metric.unit}
        </strong>
      </div>
      <div
        style={{
          height: 6,
          marginTop: 5,
          overflow: "hidden",
          borderRadius: "var(--ds-radius-full)",
          background: "var(--ds-surface-sunken)",
        }}
      >
        <div
          style={{
            width,
            height: "100%",
            borderRadius: "inherit",
            background: color,
          }}
        />
      </div>
      <div className="ds-caption" style={{ marginTop: 3, textAlign: "right" }}>
        소진 {consumedPct}% · 여유 {remainingPct}%
      </div>
    </div>
  );
}

/** 기존 대시보드 응답만으로 노출·집중도와 작업별 위험 한도를 계속 표시한다. */
export function WatchBotRiskPanel({ risk, currency }: WatchBotRiskPanelProps) {
  const { exposure, jobRisks, tripped, warned } = risk;
  const severity: RiskSeverity = tripped > 0 ? "trip" : warned > 0 ? "warn" : "ok";
  const color = SEVERITY_COLOR[severity];
  const exposureSeverity: RiskSeverity =
    exposure.exposurePct != null && exposure.exposurePct >= 95
      ? "trip"
      : exposure.exposurePct != null && exposure.exposurePct >= 80
        ? "warn"
        : "ok";
  const concentrationSeverity: RiskSeverity =
    exposure.concentrationPct != null && exposure.concentrationPct >= 40
      ? "trip"
      : exposure.concentrationPct != null && exposure.concentrationPct >= 25
        ? "warn"
        : "ok";

  return (
    <section className="ds-card">
      <div className="ds-card-head" style={{ padding: "0 0 12px" }}>
        <div className="ds-row">
          {severity === "trip" ? (
            <AlertTriangle className="ds-icon" style={{ color }} />
          ) : severity === "warn" ? (
            <Activity className="ds-icon" style={{ color }} />
          ) : (
            <ShieldCheck className="ds-icon" style={{ color }} />
          )}
          <strong className="ds-data-lg">통합 리스크</strong>
        </div>
        <span className="ds-badge" style={{ color, borderColor: color }}>
          {tripped > 0
            ? `위험 한도 초과 ${tripped}건`
            : warned > 0
              ? `주의 ${warned}건`
              : "정상"}
        </span>
      </div>

      <div className="ds-grid-2" style={{ marginTop: 12 }}>
        <RiskStat
          label="보유 비중"
          value={currency === "MIXED" ? "통화별 분리" : exposure.exposurePct == null ? "—" : `${formatNumber(exposure.exposurePct)}%`}
          detail={`보유 금액 ${watchBotAccountMoney(exposure.position, currency)}`}
          severity={exposureSeverity}
        />
        <RiskStat
          label="최대 집중도"
          value={currency === "MIXED" ? "통화별 분리" : exposure.concentrationPct == null ? "—" : `${formatNumber(exposure.concentrationPct)}%`}
          detail={`보유 ${exposure.holdings}종목`}
          severity={concentrationSeverity}
        />
      </div>

      <div className="ds-divider" />
      <div className="ds-row" style={{ justifyContent: "space-between" }}>
        <strong>작업별 위험 한도</strong>

      </div>
      {jobRisks.length === 0 ? (
        <div className="ds-empty" style={{ marginTop: 10 }}>
          리스크 한도가 설정된 작업이 없습니다. 작업 설정에서 일일손실·최대 낙폭·연속손절·동시보유 한도를 지정하면 소진율을 추적합니다.
        </div>
      ) : (
        <div style={{ display: "grid", gap: 10, marginTop: 10 }}>
          {jobRisks.map(({ job, metrics, worst }) => (
            <div
              key={job.id}
              className="ds-card ds-card--sunken"
              style={{ padding: 12 }}
            >
              <div className="ds-row" style={{ marginBottom: 8 }}>
                <span
                  className={`ds-dot ${worst === "trip" ? "ds-dot--danger" : worst === "warn" ? "ds-dot--warn" : "ds-dot--live"}`}
                />
                <strong>{job.name}</strong>
                {!job.enabled ? (
                  <span className="ds-badge ds-badge--muted">중지됨</span>
                ) : null}
              </div>
              <div className="ds-grid-4">
                {metrics.map((metric) => (
                  <RiskGauge key={metric.key} metric={metric} />
                ))}
              </div>
            </div>
          ))}
        </div>
      )}
    </section>
  );
}
