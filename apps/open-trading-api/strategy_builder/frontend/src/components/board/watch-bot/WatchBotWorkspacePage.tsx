"use client";
import { useLiveOrders } from "@/hooks/useLiveOrders";

import Link from "next/link";
import { Dialog } from "./WatchBotDialog";
import { systemStateLabel } from "@/components/system/status-display";
import { useEffect, useMemo, useState } from "react";
import {
  Loader2,
  Pause,
  Play,
  Plus,
  RefreshCw,
  Pencil,
  ShieldAlert,
  Trash2,
  Zap,
} from "@/generated/frontend-shared/ui/icons";
import { watchBotMarket } from "@/lib/watch-bot/stock-chart";
import { BoardShell } from "@/components/board/BoardShell";
import { useDsTheme } from "@/components/board/use-ds-theme";
import { DsConfirmSheet } from "@/components/ui";
import { useSheetHistory } from "@/hooks/useSheetHistory";
import { useViewportMode } from "@/hooks/useViewportMode";
import {
  admitWatchBotApprovalPolicy,
  admitWatchBotOwnership,
  decideWatchBotApproval,
  getPromotableDryJobs,
} from "@/lib/api/watch-bot";
import { computeWorkspaceRisk } from "@/lib/watch-bot/risk";
import {
  watchBotDaytimeMinuteNotice,
  watchBotPersistedSessionBlockReason,
} from "@/lib/watch-bot/runtime-events";
import { fetchRealtimeFeedStatus, type RealtimeFeedStatus } from "@/lib/api/market";
import {
  formatCount,
  formatMoney,
  formatSignedMoney,
  formatSignedPercent,
} from "@/lib/watch-bot/format";
import type {
  WatchBotEquityTailPoint,
  WatchBotJobSummary,
  WatchBotWorkspaceKind,
} from "@/types/watch-bot";
import { WatchBotJobForm } from "./WatchBotJobForm";
import { WatchBotRiskAlerts } from "./WatchBotRiskAlerts";
import { watchBotErrorText, watchBotAccountMoney, totalProfitLabel, readGapLabel, formatWatchBotTime as formatDateTime, watchBotSyncLabel, profitColor, watchBotStatusLabel, watchBotMessage } from "./workspace-display";
import { WatchBotRiskPanel } from "./WatchBotRiskPanel";
import { useWatchBotWorkspaceController } from "./useWatchBotWorkspaceController";

const STATUS_LABEL: Record<string, string> = {
  running: "실행 중",
  recovering: "복구 중",
  stopped: "정지",
  idle: "대기",
  error: "오류",
};

type WorkspaceConfirmation = {
  title: string;
  description: string;
  confirmLabel: string;
  variant: "primary" | "danger";
  action: () => void;
};

type PendingDryAction = {
  jobId: string;
  action: "start" | "run-now";
  label: string;
};

function tone(status: string): string {
  if (status === "running") return "ds-dot--live";
  if (status === "recovering" || status === "error") return "ds-dot--warn";
  return "ds-dot--idle";
}

function MiniEquity({ points }: { points?: WatchBotEquityTailPoint[] }) {
  if (!points || points.length < 2)
    return <div className="ds-empty">작업이 실행되면 자산 변동이 표시됩니다.</div>;
  const values = points.map((point) => point.equity);
  const min = Math.min(...values);
  const max = Math.max(...values);
  const span = Math.max(1, max - min);
  const path = values
    .map((value, index) => {
      const x = values.length === 1 ? 0 : (index / (values.length - 1)) * 100;
      const y = 42 - ((value - min) / span) * 38;
      return `${index === 0 ? "M" : "L"}${x.toFixed(2)},${y.toFixed(2)}`;
    })
    .join(" ");
  return (
    <svg
      viewBox="0 0 100 44"
      preserveAspectRatio="none"
      style={{ width: "100%", height: 88 }}
      aria-label="전체 자산 추이"
    >
      <path
        d={path}
        fill="none"
        stroke="var(--ds-primary)"
        strokeWidth="1.8"
        vectorEffect="non-scaling-stroke"
      />
    </svg>
  );
}

function Metric({
  label,
  value,
  toneColor,
  hint,
}: {
  label: string;
  value: string;
  toneColor?: string;
  hint?: string;
}) {
  return (
    <div className="ds-stat">
      <span className="ds-stat-label">{label}</span>
      <strong className="ds-data-lg" style={{ color: toneColor }}>
        {value}
      </strong>
      {hint ? <span className="ds-caption">{hint}</span> : null}
    </div>
  );
}


export function LivePromotion({
  busy,
  onRequestPromote,
}: {
  busy: string | null;
  onRequestPromote: (job: WatchBotJobSummary) => void;
}) {
  const [jobs, setJobs] = useState<WatchBotJobSummary[]>([]);
  const [loading, setLoading] = useState(false);
  const [phase, setPhase] = useState<"idle" | "ready" | "failed">("idle");
  const load = async () => {
    setLoading(true);
    setPhase("idle");
    try {
      setJobs(await getPromotableDryJobs("dry-run"));
      setPhase("ready");
    } catch {
      setPhase("failed");
    } finally {
      setLoading(false);
    }
  };
  return (
    <div className="ds-card" style={{ borderColor: "var(--ds-warning)" }}>
      <div className="ds-card-head">
        <div>
          <strong>모의 작업을 실전으로 복사</strong>
          <p className="ds-caption">중지된 실전 작업으로 복사합니다.</p>
        </div>
        <button
          type="button"
          className="ds-btn ds-btn--sm ds-btn--utility"
          onClick={() => void load()}
          disabled={loading}
        >
          {loading ? (
            <Loader2 className="ds-icon ds-icon--sm" />
          ) : (
            <RefreshCw className="ds-icon ds-icon--sm" />
          )}{" "}
          {phase === "failed" ? "재조회" : "후보 조회"}
        </button>
      </div>
      {loading || phase !== "ready" || jobs.length === 0 ? (
        <div className="ds-empty">
          {loading ? "조회 중" : phase === "failed" ? "승격 후보 조회 실패" : phase === "idle" ? "후보 미조회" : "승격 가능한 모의 작업이 없습니다."}
        </div>
      ) : (
        <div className="ds-row" style={{ flexWrap: "wrap" }}>
          {jobs.map((job) => (
            <button
              key={job.id}
              type="button"
              className="ds-btn ds-btn--utility"
              disabled={Boolean(busy)}
              onClick={() => onRequestPromote(job)}
            >
              {job.name} · {job.total_cycles}사이클
            </button>
          ))}
        </div>
      )}
    </div>
  );
}

export function WatchBotWorkspacePage({
  kind,
}: {
  kind: WatchBotWorkspaceKind;
}) {
  const [theme, toggleTheme] = useDsTheme();
  const viewportMode = useViewportMode();
  const controller = useWatchBotWorkspaceController(kind);
  const liveOrders = useLiveOrders();
  const [createOpen, setCreateOpen] = useState(false);
  const [confirmedJobId, setConfirmedJobId] = useState<string | null>(null);
  const [pendingDryAction, setPendingDryAction] = useState<PendingDryAction | null>(null);
  const [confirmation, setConfirmation] = useState<WorkspaceConfirmation | null>(null);
  const [approvalBusy, setApprovalBusy] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const [policyBusy, setPolicyBusy] = useState<string | null>(null);
  const [ownershipBusy, setOwnershipBusy] = useState<string | null>(null);
  const [feedStatus, setFeedStatus] = useState<RealtimeFeedStatus | null>(null);
  const confirmationSheet = useSheetHistory("watchbot-workspace-confirm");
  const dashboard = controller.dashboard;
  const risk = useMemo(
    () => (dashboard ? computeWorkspaceRisk(dashboard) : null),
    [dashboard],
  );
  const attention = useMemo(
    () => ({
      issues:
        dashboard?.jobs.filter(
          (job) => job.status === "error" || Boolean(job.last_error),
        ).length ?? 0,
      recovering:
        dashboard?.jobs.filter(
          (job) => job.status === "recovering" || Boolean(job.recovery_note),
        ).length ?? 0,
    }),
    [dashboard],
  );
  const isLive = kind === "live-order";
  useEffect(() => {
    let active = true;
    void fetchRealtimeFeedStatus()
      .then((value) => {
        if (active) setFeedStatus(value);
      })
      .catch(() => {
        if (active) setFeedStatus(null);
      });
    return () => {
      active = false;
    };
  }, [controller.state.syncedAt]);
  const pendingApprovals = useMemo(
    () =>
      dashboard?.jobs.flatMap((job) =>
        (job.approval_candidates ?? []).map((candidate) => ({ job, candidate })),
      ) ?? [],
    [dashboard],
  );
  const policyAdmissions = useMemo(
    () => dashboard?.jobs.filter((job) => job.approval_policy_status === "admission_required") ?? [],
    [dashboard],
  );
  const ownershipAdmissions = useMemo(
    () => dashboard?.jobs.flatMap((job) =>
      (job.ownership_ambiguous_symbols ?? []).map((stockCode) => ({ job, stockCode })),
    ) ?? [],
    [dashboard],
  );
  const ownershipIssues = useMemo(
    () => dashboard?.jobs.flatMap((job) =>
      (job.ownership_issues ?? []).map((issue) => ({ job, issue })),
    ) ?? [],
    [dashboard],
  );
  const ownershipAdjustments = useMemo(
    () => dashboard?.jobs.flatMap((job) =>
      (job.ownership_adjustment_history ?? []).map((adjustment) => ({ job, adjustment })),
    ) ?? [],
    [dashboard],
  );
  const decideApproval = async (
    jobId: string,
    candidateId: string,
    decision: "approve" | "reject",
    proposedQuantity: number,
    adjust: boolean,
  ) => {
    let quantity: number | undefined;
    if (decision === "approve") {
      quantity = proposedQuantity;
      if (adjust) {
        const raw = window.prompt(
          `승인 수량을 입력하세요 (1~${proposedQuantity})`,
          String(proposedQuantity),
        );
        if (raw == null) return;
        quantity = Number(raw);
        if (!Number.isInteger(quantity) || quantity < 1 || quantity > proposedQuantity) {
          window.alert("승인 수량은 제안 수량 이하의 양의 정수여야 합니다.");
          return;
        }
      }
    }
    setApprovalBusy(candidateId);
    setActionError(null);
    try {
      await decideWatchBotApproval(jobId, candidateId, decision, quantity);
      await controller.refresh(false, true);
    } catch {
      setActionError("승인 처리 실패 · 처리 상태를 재조회하세요.");
    } finally {
      setApprovalBusy(null);
    }
  };
  const requestConfirmation = (request: WorkspaceConfirmation) => {
    setConfirmation(request);
    confirmationSheet.openSheet();
  };
  const requestPolicyAdmission = (
    job: WatchBotJobSummary,
    approvalMode: "manual" | "automatic",
  ) => {
    const description = approvalMode === "automatic"
      ? `'${job.name}'은 실행 조건을 충족하면 별도 승인 없이 주문합니다.`
      : `'${job.name}'의 주문은 매번 승인 후 실행합니다.`;
    requestConfirmation({
      title: approvalMode === "automatic" ? "자동 승인 유지" : "수동 승인으로 전환",
      description,
      confirmLabel: approvalMode === "automatic" ? "자동으로 확정" : "수동으로 확정",
      variant: approvalMode === "automatic" ? "danger" : "primary",
      action: () => {
        setPolicyBusy(job.id);
        void admitWatchBotApprovalPolicy(job.id, approvalMode)
          .then(() => controller.refresh(false, true))
          .catch(() => setActionError("변경 처리 실패 · 처리 상태를 재조회하세요."))
          .finally(() => setPolicyBusy(null));
      },
    });
  };
  const requestOwnershipAdmission = (
    job: WatchBotJobSummary,
    stockCode: string,
    decision: "owned" | "not_owned",
  ) => {
    let quantity: number | undefined;
    let avgEntryPrice: number | undefined;
    if (decision === "owned") {
      const quantityRaw = window.prompt(`${stockCode} 중 이 작업이 소유한 수량을 입력하세요.`, "1");
      if (quantityRaw == null) return;
      quantity = Number(quantityRaw);
      if (!Number.isInteger(quantity) || quantity < 1) {
        window.alert("작업 소유 수량은 1 이상의 정수여야 합니다.");
        return;
      }
      const priceRaw = window.prompt(
        `${stockCode} 작업 소유분의 평균 진입가(${job.currency})를 입력하세요.`,
        "",
      );
      if (priceRaw == null) return;
      avgEntryPrice = Number(priceRaw);
      if (!Number.isFinite(avgEntryPrice) || avgEntryPrice <= 0) {
        window.alert("평균 진입가는 0보다 큰 숫자여야 합니다.");
        return;
      }
    }
    const rowKey = `${job.id}:${stockCode}`;
    const description = decision === "owned"
      ? `'${job.name}'의 ${stockCode} 중 ${quantity}주를 이 작업 소유분(평균가 ${avgEntryPrice} ${job.currency})으로 확정합니다.`
      : `'${job.name}'은 ${stockCode}의 기존 계좌 보유분을 소유하지 않은 것으로 확정합니다. 접수된 미체결 주문은 계속 확인합니다.`;
    requestConfirmation({
      title: decision === "owned" ? "작업 소유 수량 확정" : "작업 소유 아님 확정",
      description,
      confirmLabel: "소유권 확정",
      variant: decision === "owned" ? "primary" : "danger",
      action: () => {
        setOwnershipBusy(rowKey);
        void admitWatchBotOwnership(
          job.id,
          stockCode,
          decision,
          quantity,
          avgEntryPrice,
          decision === "owned",
          job.execution_provider,
          job.execution_profile,
        )
          .then(() => controller.refresh(false, true))
          .catch(() => setActionError("변경 처리 실패 · 처리 상태를 재조회하세요."))
          .finally(() => setOwnershipBusy(null));
      },
    });
  };
  const requestOwnershipScopeConfirmation = (
    job: WatchBotJobSummary,
    issue: NonNullable<WatchBotJobSummary["ownership_issues"]>[number],
  ) => {
    const rowKey = `${job.id}:${issue.stock_code}:scope`;
    requestConfirmation({
      title: "작업 소유권 범위 확인",
      description: `'${job.name}'의 ${issue.stock_code} ${issue.job_owned_quantity}주를 현재 ${watchBotStatusLabel(job.execution_provider)} / ${watchBotStatusLabel(job.execution_profile)} 실행 계좌 범위의 작업 소유분으로 확인합니다. 계좌 보유 전체를 자동 귀속하지 않습니다.`,
      confirmLabel: "현재 범위로 확인",
      variant: "primary",
      action: () => {
        setOwnershipBusy(rowKey);
        void admitWatchBotOwnership(
          job.id,
          issue.stock_code,
          "owned",
          issue.job_owned_quantity,
          undefined,
          true,
          job.execution_provider,
          job.execution_profile,
        )
          .then(() => controller.refresh(false, true))
          .catch(() => setActionError("변경 처리 실패 · 처리 상태를 재조회하세요."))
          .finally(() => setOwnershipBusy(null));
      },
    });
  };
  const requestOwnershipQuantityAdjustment = (
    job: WatchBotJobSummary,
    issue: NonNullable<WatchBotJobSummary["ownership_issues"]>[number],
  ) => {
    const raw = window.prompt(
      `${issue.stock_code}의 남길 작업 소유 수량을 입력하세요 (1~${Math.max(issue.job_owned_quantity - 1, 1)}). 평균원가는 기존 값을 유지합니다.`,
      String(issue.job_owned_quantity),
    );
    if (raw == null) return;
    const quantity = Number(raw);
    if (!Number.isInteger(quantity) || quantity < 1 || quantity >= issue.job_owned_quantity) {
      window.alert("조정 수량은 현재 작업 소유 수량보다 작은 양의 정수여야 합니다.");
      return;
    }
    const rowKey = `${job.id}:${issue.stock_code}:scope`;
    requestConfirmation({
      title: "작업 소유 수량 조정",
      description: `'${job.name}'의 ${issue.stock_code} 작업 소유분을 ${issue.job_owned_quantity}주에서 ${quantity}주로 조정합니다. 체결이 아니므로 현금·실현손익을 만들지 않고 성과 불연속을 기록합니다.`,
      confirmLabel: "수량 조정",
      variant: "primary",
      action: () => {
        setOwnershipBusy(rowKey);
        void admitWatchBotOwnership(
          job.id,
          issue.stock_code,
          "owned",
          quantity,
          undefined,
          true,
          job.execution_provider,
          job.execution_profile,
        )
          .then(() => controller.refresh(false, true))
          .catch(() => setActionError("변경 처리 실패 · 처리 상태를 재조회하세요."))
          .finally(() => setOwnershipBusy(null));
      },
    });
  };
  const acceptConfirmation = () => {
    const action = confirmation?.action;
    setConfirmation(null);
    confirmationSheet.closeSheet();
    action?.();
  };
  const requestJobAction = (jobId: string, action: "start" | "stop" | "run-now") => {
    if (isLive && action !== "stop" && !liveOrders.enabled) { setActionError(liveOrders.message); return; }
    if (viewportMode === "mobile" && !isLive && (action === "start" || action === "run-now")) {
      setPendingDryAction({
        jobId,
        action,
        label: action === "start" ? "작업을 시작할까요?" : "이 작업을 지금 실행할까요?",
      });
      return;
    }
    void controller.runAction(jobId, action).catch(() => undefined);
  };
  const acceptDryAction = () => {
    const pending = pendingDryAction;
    setPendingDryAction(null);
    if (pending) void controller.runAction(pending.jobId, pending.action).catch(() => undefined);
  };
  const closeCreate = () => {
    setCreateOpen(false);
    controller.resetLiveConfirmation();
  };
  const status = watchBotSyncLabel(controller.state.phase, controller.state.stale, controller.state.syncedAt);

  return (
    <BoardShell
      title={isLive ? "워치봇 실전" : "워치봇 모의"}
      subtitle={
        isLive ? "실계좌 자동매매" : "모의 자동매매"
      }
      active="/watch-bot"
      market={watchBotMarket(dashboard?.currency)}
      theme={theme}
      onToggleTheme={toggleTheme}
      status={
        <span className="ds-row ds-data-sm" role="status">
          <span
            className={`ds-dot ${controller.state.phase === "ready" && !controller.state.stale ? "ds-dot--live" : "ds-dot--warn"}`}
          />
          {status}
        </span>
      }
    >
      <div className="ds-row" style={{ flexWrap: "wrap", justifyContent: "space-between" }}>
        <span className="ds-caption ds-board-status-inline" role="status">{status}</span>
        {!dashboard || actionError ? <button type="button" className="ds-btn ds-btn--sm ds-btn--utility" onClick={() => { setActionError(null); void controller.refresh(false); }}>재조회</button> : null}
      </div>
      {isLive && liveOrders.message ? <p className="ds-hint" role="status">{liveOrders.message}</p> : null}
      {actionError ? <div className="ds-card" role="alert" style={{ overflowWrap: "anywhere" }}>{actionError}</div> : null}
      {controller.state.error ? (
        <div
          className="ds-card"
          style={{ color: "var(--ds-danger)", borderColor: "var(--ds-danger)", overflowWrap: "anywhere" }}
        >
          {controller.state.error}
        </div>
      ) : null}
      {controller.state.message ? (
        <div
          className="ds-card"
          style={{
            color: "var(--ds-success)",
            borderColor: "var(--ds-success)",
          }}
        >
          {controller.state.message}
        </div>
      ) : null}
      {!dashboard ? (
        <div className="ds-card">
          <div className="ds-empty">
            {controller.state.phase === "pending"
              ? "작업 목록 조회 중"
              : "조회 실패 · 표시할 자료가 없습니다."}
          </div>
        </div>
      ) : (
        <>
          <div
            className="ds-card"
            style={isLive ? { borderColor: "var(--ds-danger)" } : undefined}
          >
            <div className="ds-card-head ds-watchbot-workspace-head" style={viewportMode === "mobile" ? { display: "flex", flexDirection: "column", alignItems: "stretch", gap: 12 } : undefined}>
              <div className="ds-row" style={{ flexWrap: "wrap", flexDirection: "row", justifyContent: "flex-start", alignItems: "center" }}>
                <span
                  className={`ds-badge ${isLive ? "" : "ds-badge--solid"}`}
                  style={
                    isLive
                      ? {
                          color: "var(--ds-danger)",
                          borderColor: "var(--ds-danger)",
                        }
                      : undefined
                  }
                >
                  {isLive ? "실전" : "모의"}
                </span>
                <span className="ds-badge ds-badge--muted">
                  주문 실행: {dashboard.kill_switch || (isLive && !liveOrders.enabled) ? "차단 중" : "허용"}
                </span>
                {isLive ? (
                  <span
                    className="ds-badge"
                    style={{
                      color: "var(--ds-danger)",
                      borderColor: "var(--ds-danger)",
                    }}
                  >
                    실계좌 · 잔고 조회
                  </span>
                ) : null}
              </div>
              <div className="ds-row ds-watchbot-workspace-actions" style={viewportMode === "mobile" ? { display: "grid", gridTemplateColumns: "minmax(0, 1fr)", gap: 8, width: "100%" } : undefined}>
                <button
                  type="button"
                  className="ds-btn ds-btn--sm ds-btn--utility"
                  disabled={Boolean(controller.state.busy)}
                  onClick={() => void controller.refresh(false)}
                >
                  <RefreshCw className="ds-icon ds-icon--sm" /> 새로고침
                </button>
                <button
                  type="button"
                  className="ds-btn ds-btn--sm ds-btn--utility"
                  disabled={controller.state.busy === "kill-switch"}
                  onClick={() => {
                    const next = !dashboard.kill_switch;
                    requestConfirmation({
                      title: "킬스위치 확인",
                      description: next
                        ? "이 화면의 모든 워치봇 주문 실행을 차단합니다. 기존 보유분을 매도하거나 접수된 주문을 취소하지 않습니다. 킬스위치를 해제하면 활성 작업의 주문 실행이 재개됩니다."
                        : "활성 워치봇 작업의 주문 실행을 다시 허용합니다.",
                      confirmLabel: next ? "킬스위치 켜기" : "킬스위치 해제",
                      variant: "danger",
                      action: () => void controller.setKillSwitch(next).catch(() => undefined),
                    });
                  }}
                >
                  <ShieldAlert className="ds-icon ds-icon--sm" /> 킬스위치{" "}
                  {dashboard.kill_switch ? "해제" : "켜기"}
                </button>
                <button
                  type="button"
                  className="ds-btn ds-btn--sm ds-btn--primary"
                  onClick={() => setCreateOpen(true)}
                >
                  <Plus className="ds-icon ds-icon--sm" /> 새 작업
                </button>
              </div>
            </div>
            <div className="ds-grid-4">
              <Metric
                label="현재 자산"
                value={formatMoney(dashboard.performance.current_equity, dashboard.currency)}
              />
              <Metric
                label="총손익"
                value={
                  totalProfitLabel(dashboard.performance.total_pnl, dashboard.performance.total_return_pct, dashboard.currency)
                }
                toneColor={
                  profitColor(dashboard.performance.total_pnl)
                }
              />
              <Metric
                label="가용 현금"
                value={watchBotAccountMoney(dashboard.account.available_cash, dashboard.currency)}
                hint={`마지막 계좌 조회 ${formatDateTime(dashboard.account.updated_at)}`}
              />
              <Metric
                label="노출 / 집중"
                value={
                  dashboard.currency === "MIXED"
                    ? "통화별 분리"
                    : `${risk?.exposure.exposurePct == null ? "—" : `${risk.exposure.exposurePct.toFixed(1)}%`} / ${risk?.exposure.concentrationPct == null ? "—" : `${risk.exposure.concentrationPct.toFixed(1)}%`}`
                }
              />
            </div>
            <MiniEquity points={dashboard.equity_tail} />
          </div>

          {risk ? (
            <WatchBotRiskAlerts
              risk={risk}
              killSwitch={dashboard.kill_switch}
              attention={attention}
            />
          ) : null}
          {risk ? <WatchBotRiskPanel risk={risk} currency={dashboard.currency} /> : null}
          <div className="ds-card">
            <div className="ds-card-head">
              <div>
                <strong className="ds-data-lg">실시간 데이터 연결</strong>
                <p className="ds-caption">최근 시세 수신 간격과 연결 복구 현황입니다.</p>
              </div>
              <span className={`ds-badge ${feedStatus?.reachable ? "ds-badge--solid" : "ds-badge--muted"}`}>
                {feedStatus == null ? "연결 확인 중" : feedStatus.reachable ? "정상 연결" : "연결 확인 필요"}
              </span>
            </div>
            <div className="ds-grid-4">
              <Metric label="최대 수신 간격" value={readGapLabel(feedStatus?.slo?.read_gap_max_us)} />
              <Metric label="시세 전달 오류" value={String(feedStatus?.slo?.publish_errors ?? "—")} />
              <Metric label="재연결 횟수" value={String(feedStatus?.slo?.reconnects ?? "—")} />
            </div>
            <p className="ds-caption">시세 {systemStateLabel(feedStatus?.slo?.startup_state)} · 최근 인증 {feedStatus?.slo?.token_last_success_at ? formatDateTime(feedStatus.slo.token_last_success_at) : "확인 중"}</p>
          </div>
          {isLive ? (
            <LivePromotion
              busy={controller.state.busy}
              onRequestPromote={(job) => {
                requestConfirmation({
                  title: "실전 전환 확인",
                  description: `'${job.name}'을 중지된 실전 작업으로 복사할까요?`,
                  confirmLabel: "중지된 실전 작업 생성",
                  variant: "danger",
                  action: () => void controller.promote(job.id).catch(() => undefined),
                });
              }}
            />
          ) : null}

          {isLive && (policyAdmissions.length > 0) ? (
            <div className="ds-card ds-card--flush">
              <div className="ds-card-head">
                <div>
                  <strong className="ds-data-lg">기존 실전 작업 승인 방식</strong>
                  <p className="ds-caption">기존 실전 작업의 승인 방식을 확인하세요. 자동 승인 유지 또는 수동 승인을 선택하기 전까지 주문이 차단됩니다.</p>
                </div>
                <span className={`ds-badge ds-direction-info ${policyAdmissions.length > 0 ? "ds-badge--down" : "ds-badge--muted"}`}>{policyAdmissions.length}건 필요</span>
              </div>
              {policyAdmissions.length === 0 ? (
                <div className="ds-empty">승인 방식 확인이 필요한 작업이 없습니다.</div>
              ) : (
                <div className="ds-table-scroll">
                  <table className="ds-table">
                    <thead><tr><th>작업</th><th>현재 승인 방식</th><th>승인 방식 선택</th></tr></thead>
                    <tbody>{policyAdmissions.map((job) => (
                      <tr key={job.id} data-market={watchBotMarket(job.currency)}>
                        <td>{job.name}<div className="ds-caption">{job.id}</div></td>
                        <td>{job.approval_mode ? watchBotStatusLabel(job.approval_mode) : "기존 자동 승인"}<div className="ds-caption">승인 설정 버전 {job.approval_policy_version ?? 0}</div></td>
                        <td><div className="ds-row" style={{ flexWrap: "wrap" }}>
                          <button type="button" className="ds-btn ds-btn--sm ds-btn--primary" disabled={policyBusy === job.id} onClick={() => requestPolicyAdmission(job, "manual")}>수동 승인 적용</button>
                          <button type="button" className="ds-btn ds-btn--sm ds-btn--danger" disabled={policyBusy === job.id} onClick={() => requestPolicyAdmission(job, "automatic")}>자동 승인 유지</button>
                        </div></td>
                      </tr>
                    ))}</tbody>
                  </table>
                </div>
              )}
            </div>
          ) : null}

          {isLive && (ownershipAdmissions.length + ownershipIssues.length > 0) ? (
            <div className="ds-card ds-card--flush">
              <div className="ds-card-head">
                <div>
                  <strong className="ds-data-lg">작업 보유 수량 확인</strong>
                  <p className="ds-caption">소유 수량·계좌 미확정 작업 · 매수·매도 차단</p>
                </div>
                <span className={`ds-badge ds-direction-info ${ownershipAdmissions.length + ownershipIssues.length > 0 ? "ds-badge--down" : "ds-badge--muted"}`}>{ownershipAdmissions.length + ownershipIssues.length}건 필요</span>
              </div>
              {ownershipAdmissions.length === 0 && ownershipIssues.length === 0 ? (
                <div className="ds-empty">소유권 결정이나 범위 확인이 필요한 종목이 없습니다.</div>
              ) : (
                <div className="ds-table-scroll">
                  <table className="ds-table">
                    <thead><tr><th>작업</th><th>종목 / 진단</th><th>소유권 결정</th></tr></thead>
                    <tbody>{ownershipIssues.map(({ job, issue }) => {
                      const rowKey = `${job.id}:${issue.stock_code}:${issue.kind}:${issue.status}`;
                      return (
                        <tr key={rowKey}>
                          <td>{job.name}<div className="ds-caption">{job.id}</div></td>
                          <td>{issue.stock_code} · {issue.job_owned_quantity}주<div className="ds-caption">{watchBotMessage(issue.message)}</div><div className="ds-caption">보유 확인: {watchBotStatusLabel(issue.status)}</div>{issue.performance_discontinuity ? <div className="ds-caption">성과 불연속 · 비거래 귀속 조정 {issue.last_operator_adjustment ? `${issue.last_operator_adjustment.before_quantity}→${issue.last_operator_adjustment.after_quantity}주` : "기록됨"}</div> : null}</td>
                          <td><div className="ds-row" style={{ flexWrap: "wrap" }}>
                            {issue.kind === "execution_scope_mismatch" ? <span className="ds-caption">증권사 보유 수량 확인 필요</span> : issue.kind.startsWith("ownership_scope_") ? <button type="button" className="ds-btn ds-btn--sm ds-btn--primary" disabled={ownershipBusy === rowKey} onClick={() => requestOwnershipScopeConfirmation(job, issue)}>현재 실행 범위로 확인</button> : null}
                            {issue.job_owned_quantity > 1 ? <button type="button" className="ds-btn ds-btn--sm ds-btn--utility" disabled={ownershipBusy === rowKey} onClick={() => requestOwnershipQuantityAdjustment(job, issue)}>작업 소유 수량 조정</button> : null}
                            {issue.job_owned_quantity > 0 ? <button type="button" className="ds-btn ds-btn--sm ds-btn--danger" disabled={ownershipBusy === rowKey} onClick={() => requestOwnershipAdmission(job, issue.stock_code, "not_owned")}>작업 소유 아님</button> : null}
                          </div></td>
                        </tr>
                      );
                    })}{ownershipAdmissions.map(({ job, stockCode }) => {
                      const rowKey = `${job.id}:${stockCode}`;
                      return (
                        <tr key={rowKey}>
                          <td>{job.name}<div className="ds-caption">{job.id}</div></td>
                          <td>{stockCode}<div className="ds-caption">계좌 보유량은 자동 귀속하지 않음</div></td>
                          <td><div className="ds-row" style={{ flexWrap: "wrap" }}>
                            <button type="button" className="ds-btn ds-btn--sm ds-btn--primary" disabled={ownershipBusy === rowKey} onClick={() => requestOwnershipAdmission(job, stockCode, "owned")}>작업 소유 수량 입력</button>
                            <button type="button" className="ds-btn ds-btn--sm ds-btn--danger" disabled={ownershipBusy === rowKey} onClick={() => requestOwnershipAdmission(job, stockCode, "not_owned")}>작업 소유 아님</button>
                          </div></td>
                        </tr>
                      );
                    })}</tbody>
                  </table>
                </div>
              )}
              {ownershipAdjustments.length > 0 ? <div className="ds-stack">
                <strong>비거래 귀속 조정 이력</strong>
                {ownershipAdjustments.map(({ job, adjustment }) => <div className="ds-caption" key={`${job.id}:${adjustment.stock_code}:${formatDateTime(adjustment.adjusted_at)}:${watchBotStatusLabel(adjustment.decision)}`}>
                  {formatDateTime(adjustment.adjusted_at)} · {job.name} / {adjustment.stock_code} · {adjustment.before_quantity}→{adjustment.after_quantity}주 · {watchBotStatusLabel(adjustment.decision)}
                </div>)}
              </div> : null}
            </div>
          ) : null}

          {isLive && (pendingApprovals.length > 0) ? (
            <div className="ds-card ds-card--flush">
              <div className="ds-card-head">
                <div>
                  <strong className="ds-data-lg">실주문 승인 대기</strong>
                  <p className="ds-caption">실행 조건을 충족한 승인 대기 주문입니다.</p>
                </div>
                <span className="ds-badge ds-badge--muted">{pendingApprovals.length}건 대기</span>
              </div>
              {pendingApprovals.length === 0 ? (
                <div className="ds-empty">승인 대기 후보가 없습니다.</div>
              ) : (
                <div className="ds-table-scroll">
                  <table className="ds-table">
                    <thead><tr><th>작업 / 종목</th><th>방향</th><th className="ds-t-right">제안 수량</th><th>조건 확인</th><th>결정</th></tr></thead>
                    <tbody>{pendingApprovals.map(({ job, candidate }) => (
                      <tr key={candidate.id}>
                        <td>{job.name}<div className="ds-caption">{candidate.stock_code}</div></td>
                        <td>{watchBotStatusLabel(candidate.side)}</td>
                        <td className="ds-t-right">{formatCount(candidate.proposed_quantity)}</td>
                        <td>{formatDateTime(candidate.guards_passed_at)}</td>
                        <td><div className="ds-row" style={{ flexWrap: "wrap" }}>
                          <button type="button" className="ds-btn ds-btn--sm ds-btn--primary" disabled={approvalBusy === candidate.id} onClick={() => void decideApproval(job.id, candidate.id, "approve", candidate.proposed_quantity, false)}>승인</button>
                          <button type="button" className="ds-btn ds-btn--sm ds-btn--utility" disabled={approvalBusy === candidate.id} onClick={() => void decideApproval(job.id, candidate.id, "approve", candidate.proposed_quantity, true)}>수량 조정</button>
                          <button type="button" className="ds-btn ds-btn--sm ds-btn--danger" disabled={approvalBusy === candidate.id} onClick={() => void decideApproval(job.id, candidate.id, "reject", candidate.proposed_quantity, false)}>거절</button>
                        </div></td>
                      </tr>
                    ))}</tbody>
                  </table>
                </div>
              )}
            </div>
          ) : null}

          <div className="ds-card ds-card--flush">
            <div className="ds-card-head">
              <div>
                <strong className="ds-data-lg">계좌 보유 현황</strong>
                <p className="ds-caption">계좌별 보유종목을 통화별로 표시합니다. 갱신이 늦은 자료는 별도로 안내합니다.</p>
              </div>
              <span className="ds-caption" style={{ flex: "none", whiteSpace: "nowrap" }}>{dashboard.account_sources.length}계좌 · {dashboard.portfolio_positions.length}포지션</span>
            </div>
            <div className="ds-table-scroll">
              <table className="ds-table">
                <thead><tr><th>계좌 구분</th><th>종목</th><th className="ds-t-right">수량</th><th className="ds-t-right">평가액</th><th>조회 시각</th></tr></thead>
                <tbody>
                  {dashboard.portfolio_positions.length === 0 ? (
                    <tr><td colSpan={5} className="ds-empty">조회된 보유 종목이 없습니다.</td></tr>
                  ) : dashboard.portfolio_positions.map((position) => (
                    <tr key={position.key} data-market={watchBotMarket(position.currency)}>
                      <td>{watchBotStatusLabel(position.provider)} / {watchBotStatusLabel(position.profile)} / 계좌 {position.account}<div className="ds-caption">{position.currency}</div></td>
                      <td>{position.stock_name || position.stock_code}<div className="ds-caption">{position.stock_code}</div></td>
                      <td className="ds-t-right">{formatCount(position.quantity)}</td>
                      <td className="ds-t-right">{formatMoney(position.eval_amount, position.currency)}</td>
                      <td><span className={`ds-badge ${position.stale ? "ds-badge--muted" : "ds-badge--solid"}`}>{position.stale ? "이전 자료" : "조회 완료"}</span><div className="ds-caption">{formatDateTime(position.observed_at)}</div></td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </div>

          <div className="ds-card ds-card--flush">
            <div className="ds-card-head">
              <strong className="ds-data-lg">
                감시 작업 · {dashboard.jobs.length}
              </strong>

            </div>
            <div className={viewportMode === "mobile" ? "ds-watchbot-card-list" : "ds-table-scroll"}>
              <table className={viewportMode === "mobile" ? "ds-watchbot-card-table ds-watchbot-job-card-table" : "ds-table"}>
                <thead>
                  <tr>
                    <th>상태</th>
                    <th>작업 / 전략</th>
                    <th>종목</th>
                    <th>최근 실행 / 복구</th>
                    <th className="ds-t-right">성과</th>
                    <th>조작</th>
                  </tr>
                </thead>
                <tbody>
                  {dashboard.jobs.length === 0 ? (
                    <tr>
                      <td colSpan={6} className="ds-empty">
                        아직 만든 작업이 없습니다. 위의 「새 작업」으로 전략·감시 종목·매수 크기를 정하면 여기에 나타납니다.
                      </td>
                    </tr>
                  ) : null}
                  {dashboard.jobs.map((job) => {
                    const busy =
                      controller.state.busy?.endsWith(`:${job.id}`) ?? false;
                    const sessionBlockReason =
                      watchBotPersistedSessionBlockReason(job.market_session);
                    const daytimeNotice = watchBotDaytimeMinuteNotice(
                      job.market_session,
                      job.signal_timeframe,
                    );
                    const requireConfirm = isLive;
                    const rowConfirmed =
                      controller.liveConfirmed && confirmedJobId === job.id;
                    return (
                      <tr key={job.id} data-market={watchBotMarket(job.currency)}>
                        <td data-label="상태">
                          <span className="ds-row">
                            <span className={`ds-dot ${tone(job.status)}`} />
                            {STATUS_LABEL[job.status] ?? watchBotStatusLabel(job.status)}
                          </span>
                        </td>
                        <td data-label="작업 / 전략">
                          <Link
                            href={`/watch-bot/jobs/${encodeURIComponent(job.id)}`}
                            style={{ fontWeight: 700 }}
                          >
                            {job.name}
                          </Link>
                          <div className="ds-caption">
                            {job.strategy_name} · {job.signal_timeframe}
                            {["daytime", "premarket", "regular", "after"].includes(
                              job.market_session ?? "",
                            )
                              ? job.us_daily_signal_timing === "at_market_close"
                                ? " · 일봉 장 마감 즉시 신호"
                                : " · 일봉 정산 뒤 신호"
                              : null}
                          </div>
                          {job.approval_mode === "manual" && job.allow_auto_protective_exit ? (
                            <span
                              className="ds-badge"
                              style={{ color: "var(--ds-danger)", borderColor: "var(--ds-danger)" }}
                              title="수동 승인 모드이지만 하드 보호 청산은 승인 없이 자동 실행됩니다"
                            >
                              보호 청산 자동
                            </span>
                          ) : null}
                          {job.buy_halt ? (
                            <div className="ds-caption" style={{ color: "var(--ds-danger)" }}>
                              매수 보류 · {watchBotMessage(job.buy_halt.reason)}
                            </div>
                          ) : null}
                          {job.last_error ? (
                            <div className="ds-caption" style={{ color: "var(--ds-danger)", overflowWrap: "anywhere" }}>
                              실행 오류 · {watchBotErrorText(job.last_error)}
                            </div>
                          ) : null}
                          {sessionBlockReason ? (
                            <div className="ds-caption" style={{ color: "var(--ds-danger)" }}>
                              수정 필요 · {sessionBlockReason}
                            </div>
                          ) : null}
                          {daytimeNotice ? (
                            <div className="ds-caption" role="note" data-testid="watch-bot-daytime-notice">
                              {daytimeNotice}
                            </div>
                          ) : null}
                        </td>
                        <td data-label="종목">{job.stock_count}종목</td>
                        <td data-label="최근 실행 / 복구" className="ds-data-sm">
                          {formatDateTime(job.last_run_at)}
                          <div className="ds-caption">
                            {watchBotMessage(job.recovery_note ?? job.last_checkpoint_message)}
                          </div>
                        </td>
                        <td data-label="성과" className="ds-t-right">
                          {formatSignedMoney(job.performance.total_pnl, job.currency)}
                          <div className="ds-caption">
                            {formatSignedPercent(
                              job.performance.total_return_pct,
                            )}
                          </div>
                        </td>
                        <td data-label="조작">
                          <div
                            className="ds-row"
                            style={{ flexWrap: "wrap", gap: 4 }}
                          >
                            {requireConfirm ? (
                              <label className="ds-row ds-caption ds-watchbot-live-confirm">
                                <input
                                  type="checkbox"
                                  checked={rowConfirmed}
                                  onChange={(event) => {
                                    setConfirmedJobId(
                                      event.target.checked ? job.id : null,
                                    );
                                    controller.setLiveConfirmed(
                                      event.target.checked,
                                    );
                                  }}
                                />{" "}
                                실계좌 확인
                              </label>
                            ) : null}
                            {job.status === "running" ? (
                              <button
                                type="button"
                                className="ds-icon-btn"
                                title="정지"
                                aria-label={`${job.name} 정지`}
                                disabled={busy}
                                onClick={() => requestJobAction(job.id, "stop")}
                              >
                                <Pause className="ds-icon ds-icon--sm" />
                              </button>
                            ) : (
                              <button
                                type="button"
                                className="ds-icon-btn"
                                title="시작"
                                aria-label={`${job.name} 시작`}
                                disabled={
                                  busy ||
                                  Boolean(sessionBlockReason) ||
                                  (isLive && !liveOrders.enabled) ||
                                  (requireConfirm && !rowConfirmed)
                                }
                                onClick={() => requestJobAction(job.id, "start")}
                              >
                                <Play className="ds-icon ds-icon--sm" />
                              </button>
                            )}
                            {/* 수정 — 종전에는 잡 이름 링크가 유일한 편집 경로라
                                눌리는 줄 몰랐다("실행되고 있는 전략의 수정 버튼이
                                안 보인다"). 실행 중에도 열 수 있다: 상세 화면이
                                실행 상태를 보고 저장 후 재시작을 알아서 처리한다. */}
                            <Link
                              href={`/watch-bot/jobs/${encodeURIComponent(job.id)}`}
                              className="ds-icon-btn"
                              title="수정"
                              aria-label={`${job.name} 수정`}
                            >
                              <Pencil className="ds-icon ds-icon--sm" />
                            </Link>
                            <button
                              type="button"
                              className="ds-icon-btn"
                              title="즉시 실행"
                              aria-label={`${job.name} 즉시 실행`}
                              disabled={
                                busy ||
                                Boolean(sessionBlockReason) ||
                                  (isLive && !liveOrders.enabled) ||
                                (isLive && !rowConfirmed)
                              }
                              onClick={() => requestJobAction(job.id, "run-now")}
                            >
                              <Zap className="ds-icon ds-icon--sm" />
                            </button>
                            <button
                              type="button"
                              className="ds-icon-btn"
                              title="삭제"
                              aria-label={`${job.name} 삭제`}
                              disabled={busy}
                              onClick={() => {
                                requestConfirmation({
                                  title: "워치봇 작업 삭제",
                                  description: `'${job.name}'과 성과·이벤트를 삭제할까요?`,
                                  confirmLabel: "삭제",
                                  variant: "danger",
                                  action: () => void controller.runAction(job.id, "delete").catch(() => undefined),
                                });
                              }}
                            >
                              <Trash2 className="ds-icon ds-icon--sm" />
                            </button>
                          </div>
                          {pendingDryAction?.jobId === job.id ? (
                            <div className="ds-watchbot-inline-confirm" role="group" aria-label={`${job.name} 모의 작업 확인`}>
                              <span>{pendingDryAction.label}</span>
                              <button type="button" className="ds-btn ds-btn--sm ds-btn--primary" onClick={acceptDryAction}>실행</button>
                              <button type="button" className="ds-btn ds-btn--sm ds-btn--utility" onClick={() => setPendingDryAction(null)}>취소</button>
                            </div>
                          ) : null}
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          </div>

          <div className="ds-card ds-card--flush">
            <div className="ds-card-head">
              <strong className="ds-data-lg">
                감시 종목 · {dashboard.stocks.length}
              </strong>

            </div>
            <div
              className={viewportMode === "mobile" ? "ds-watchbot-card-list" : "ds-table-scroll"}
              style={viewportMode === "mobile" ? undefined : { maxHeight: 360 }}
            >
              <table className={viewportMode === "mobile" ? "ds-watchbot-card-table ds-watchbot-stock-card-table" : "ds-table"}>
                <thead>
                  <tr>
                    <th>작업</th>
                    <th>종목</th>
                    <th>신호</th>
                    <th className="ds-t-right">현재가</th>
                    <th className="ds-t-right">수량</th>
                    <th className="ds-t-right">평가손익</th>
                    <th>주문</th>
                  </tr>
                </thead>
                <tbody>
                  {[...dashboard.stocks]
                    .sort(
                      (a, b) =>
                        Number((b.strategy_qty ?? b.holding_qty ?? 0) > 0) -
                        Number((a.strategy_qty ?? a.holding_qty ?? 0) > 0),
                    )
                    .map((stock) => (
                      <tr key={`${stock.job_id}:${stock.code}`} data-market={watchBotMarket(stock.currency)}>
                        <td data-label="작업">{stock.job_name}</td>
                        <td data-label="종목">
                          <Link
                            href={`/watch-bot/jobs/${encodeURIComponent(stock.job_id)}/stocks/${encodeURIComponent(stock.code)}`}
                          >
                            {stock.name} · {stock.code}
                          </Link>
                        </td>
                        <td data-label="신호">
                          <span
                            className={`ds-badge ds-direction-info ${stock.last_signal_action === "BUY" ? "ds-badge--up" : stock.last_signal_action === "SELL" ? "ds-badge--down" : "ds-badge--muted"}`}
                          >
                            {watchBotStatusLabel(stock.last_signal_action ?? "HOLD")}
                          </span>
                          <div className="ds-caption">
                            {watchBotMessage(stock.last_signal_reason)}
                          </div>
                        </td>
                        <td data-label="현재가" className="ds-t-right">
                          {formatMoney(stock.last_price, stock.currency)}
                        </td>
                        <td data-label="수량" className="ds-t-right">
                          {formatCount(stock.strategy_qty ?? stock.holding_qty)}
                        </td>
                        <td data-label="평가손익" className="ds-t-right">
                          {formatSignedMoney(stock.strategy_unrealized_pnl, stock.currency)}
                        </td>
                        <td data-label="주문">{watchBotStatusLabel(stock.last_order_status)}</td>
                      </tr>
                    ))}
                </tbody>
              </table>
            </div>
          </div>
        </>
      )}

      {createOpen ? (
        <Dialog title={kind === "live-order" ? "새 워치봇 작업 · 실전 — 실계좌 · 6단계 설정" : "새 워치봇 작업 · 모의 · 6단계 설정"} onClose={closeCreate}>
          <WatchBotJobForm
            key={`create:${kind}`}
            kind={kind}
            busy={Boolean(controller.state.busy)}
            liveConfirmed={controller.liveConfirmed}
            onLiveConfirmed={controller.setLiveConfirmed}
            onCancel={closeCreate}
            onSave={async (request, runAfterSave) => {
              await controller.saveJob(request, runAfterSave);
              closeCreate();
            }}
          />
        </Dialog>
      ) : null}
      {viewportMode === "desktop" && confirmationSheet.open && confirmation ? (
        <Dialog title={confirmation.title} onClose={confirmationSheet.closeSheet}>
          <p>{confirmation.description}</p>
          <div className="ds-row" style={{ justifyContent: "flex-end", marginTop: 16 }}>
            <button type="button" className="ds-btn ds-btn--utility" onClick={confirmationSheet.closeSheet}>취소</button>
            <button type="button" className={`ds-btn ${confirmation.variant === "danger" ? "ds-btn--danger" : "ds-btn--primary"}`} onClick={acceptConfirmation}>{confirmation.confirmLabel}</button>
          </div>
        </Dialog>
      ) : null}
      <DsConfirmSheet
        open={viewportMode === "mobile" && confirmationSheet.open && Boolean(confirmation)}
        title={confirmation?.title ?? "조작 확인"}
        description={confirmation?.description}
        variant={confirmation?.variant ?? "primary"}
        confirmLabel={confirmation?.confirmLabel ?? "확인"}
        cancelLabel="취소"
        onConfirm={acceptConfirmation}
        onClose={confirmationSheet.closeSheet}
      />
    </BoardShell>
  );
}
