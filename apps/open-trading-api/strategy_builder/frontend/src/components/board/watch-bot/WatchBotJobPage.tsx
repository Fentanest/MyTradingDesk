"use client";
import { WatchBotBrokerStopProtection } from "./WatchBotBrokerStopProtection";
import { useLiveOrders } from "@/hooks/useLiveOrders";

import { formatCycleLatencyMs, watchBotErrorText, watchBotAccountMoney, formatWatchBotTime as formatDateTime, watchBotSyncLabel, watchBotErrorMessage, watchBotStatusLabel, watchBotMessage } from "./workspace-display";

// N7-F renders persisted quote protection in the existing status area.
// A candle-backed last_price is not evidence that software protection is active.

import Link from "next/link";
import { Dialog } from "./WatchBotDialog";
import { rebaseWatchBotProtection } from "@/lib/api/watch-bot";
import { useState } from "react";
import { useRouter, useSearchParams } from "next/navigation";
import { ArrowLeft, Pause, Play, RefreshCw, Trash2, Zap } from "@/generated/frontend-shared/ui/icons";
import { watchBotMarket } from "@/lib/watch-bot/stock-chart";
import { BoardShell } from "@/components/board/BoardShell";
import { useDsTheme } from "@/components/board/use-ds-theme";
import { DsConfirmSheet } from "@/components/ui";
import { useSheetHistory } from "@/hooks/useSheetHistory";
import { useViewportMode } from "@/hooks/useViewportMode";
import { computeJobRiskMetrics, riskSourceLabel, type RiskSeverity } from "@/lib/watch-bot/risk";
import { watchBotTotalReturnPct } from "@/lib/watch-bot/analytics";
import {
  formatCount,
  formatMoney,
  formatSignedMoney,
  formatSignedPercent,
} from "@/lib/watch-bot/format";
import { WATCH_BOT_WORKSPACE_KIND } from "@/lib/watch-bot-profile";
import {
  eventSourceDisplayName,
  watchBotPersistedSessionBlockReason,
} from "@/lib/watch-bot/runtime-events";
import type {
  WatchBotEffectivePolicy,
  WatchBotEvent,
  WatchBotPersistedJob,
} from "@/types/watch-bot";
import { WatchBotAnalyticsPanel } from "./WatchBotAnalyticsPanel";
import { WatchBotJobForm } from "./WatchBotJobForm";
import { watchBotSizingOverrideNotice } from "./useWatchBotJobFormState";
import { useWatchBotWorkspaceController } from "./useWatchBotWorkspaceController";

const TABS = ["overview", "stocks", "analytics", "settings", "events"] as const;
const RISK_SEVERITY_LABEL: Record<RiskSeverity, string> = { ok: "여유", warn: "주의", trip: "한도 도달" };
type Tab = (typeof TABS)[number];
const TAB_LABEL: Record<Tab, string> = {
  overview: "개요",
  stocks: "종목",
  analytics: "성과 분석",
  settings: "설정",
  events: "이벤트",
};

type JobConfirmation = {
  title: string;
  description: string;
  confirmLabel: string;
  action: () => void;
};

type PendingDryAction = {
  action: "start" | "run-now";
  label: string;
};

function Metric({
  label,
  value,
  hint,
}: {
  label: string;
  value: string;
  hint?: string;
}) {
  return (
    <div className="ds-stat">
      <span className="ds-stat-label">{label}</span>
      <strong className="ds-data-md">{value}</strong>
      {hint ? <span className="ds-caption">{hint}</span> : null}
    </div>
  );
}

function Overview({
  job,
  effectivePolicy,
}: {
  job: WatchBotPersistedJob;
  effectivePolicy?: WatchBotEffectivePolicy | null;
}) {
  const holdings = job.stocks.filter(
    (stock) => (stock.strategy_qty ?? stock.holding_qty ?? 0) > 0,
  ).length;
  const risks = computeJobRiskMetrics(
    job.config.id,
    job.config,
    job.performance,
    holdings,
    job.config.risk_policy,
    job.runtime.risk_usage,
    effectivePolicy,
  );
  const curve = job.equity_curve;
  const values = curve.map((point) => point.equity);
  const min = values.length ? Math.min(...values) : 0;
  const max = values.length ? Math.max(...values) : 1;
  const span = Math.max(1, max - min);
  const path = values
    .map(
      (value, index) =>
        `${index ? "L" : "M"}${values.length < 2 ? 0 : (index / (values.length - 1)) * 100},${42 - ((value - min) / span) * 38}`,
    )
    .join(" ");
  const eventSources = Object.entries(job.runtime.event_sources ?? {});
  const benchmarkResolutions = Object.entries(job.config.benchmark_resolutions ?? {});
  return (
    <div className="ds-stack">
      <div className="ds-grid-4">
        <Metric
          label="현재 자산"
          value={formatMoney(job.performance.current_equity, job.currency)}
        />
        <Metric
          label="누적 수익률"
          value={formatSignedPercent(watchBotTotalReturnPct(job))}
        />
        <Metric
          label="실현 / 미실현"
          value={`${formatSignedMoney(job.performance.realized_pnl, job.currency)} / ${formatSignedMoney(job.performance.unrealized_pnl, job.currency)}`}
        />
        <Metric
          label="승률"
          value={
            job.performance.win_rate_pct == null
              ? "—"
              : `${job.performance.win_rate_pct.toFixed(2)}%`
          }
        />
      </div>
      <div className="ds-grid-2">
        <div className="ds-card">
          <div className="ds-card-head">
            <strong>실행·복구 상태</strong>
            <span className="ds-badge ds-badge--muted">
              {watchBotStatusLabel(job.runtime.status)}
            </span>
          </div>
          <p className="ds-caption" title={`상태 시작: ${formatDateTime(job.runtime.since)} · 마지막 시세: ${formatDateTime(job.runtime.last_fresh_quote_at)}`}>
            <span className={`ds-badge ds-direction-info ${job.runtime.protection_status === "active" ? "ds-badge--muted" : "ds-badge--down"}`}>
              {job.runtime.reason === "protection_not_required" ? "보호 대상 없음" : job.runtime.protection_status === "active" ? "보호 시세 정상" : "보호 주문용 시세 수신 중단"}
            </span>
          </p>
          <div className="ds-grid-2">
            <Metric
              label="최근 실행"
              value={formatDateTime(job.runtime.last_run_at)}
            />
            <Metric
              label="다음 실행"
              value={formatDateTime(job.runtime.next_run_at)}
            />
            <Metric
              label="사이클 / 주문"
              value={`${formatCount(job.runtime.total_cycles)} / ${formatCount(job.runtime.total_orders)}`}
            />
            <Metric
              label="실패"
              value={formatCount(job.runtime.total_failures)}
              hint={job.runtime.last_error ? "실행 실패" : undefined}
            />
          </div>
          {job.runtime.last_error ? (
            <>
            <p className="ds-caption" style={{ marginTop: 8, color: "var(--ds-danger)", overflowWrap: "anywhere" }}>
              실행 오류 · {watchBotErrorText(job.runtime.last_error)}
            </p>
            {job.runtime.last_error !== watchBotErrorText(job.runtime.last_error) ? (
              <details>
                <summary>오류 원문</summary>
                <pre style={{ whiteSpace: "pre-wrap", overflowWrap: "anywhere" }}>{job.runtime.last_error}</pre>
              </details>
            ) : null}
            </>
          ) : null}
          {job.runtime.buy_halt ? (
            <p className="ds-caption" style={{ marginTop: 8, color: "var(--ds-danger)" }}>
              매수 보류 · {watchBotMessage(job.runtime.buy_halt.reason)} · {formatDateTime(job.runtime.buy_halt.since)}부터
            </p>
          ) : null}
          {job.runtime.last_cycle_metrics ? (
            <p className="ds-caption" style={{ marginTop: 8 }}>
              최근 평가 소요 {formatCycleLatencyMs(job.runtime.last_cycle_metrics.logical_cycle_total ?? job.runtime.last_cycle_metrics.evaluation_attempt_total)}
              {" "}(이력·봉 {formatCycleLatencyMs(job.runtime.last_cycle_metrics.stages.store_history)}
              {" · "}지표·그래프 {formatCycleLatencyMs(job.runtime.last_cycle_metrics.stages.indicators_graph)}
              {" · "}주문 전송 {formatCycleLatencyMs(job.runtime.last_cycle_metrics.stages.order_transport)})
            </p>
          ) : null}
          <p className="ds-caption" style={{ marginTop: 8 }}>
            {watchBotMessage(job.runtime.recovery_note ?? job.runtime.last_checkpoint_message)}
          </p>
        </div>
        <div className="ds-card">
          <div className="ds-card-head">
            <strong>계좌 현황</strong>
            <span className="ds-caption">
              {job.config.dry_run ? "모의 계좌" : "실계좌"} · 마지막 계좌 조회 {formatDateTime(job.account.updated_at)}
            </span>
          </div>
          <div className="ds-grid-2">
            <Metric
              label="총 평가"
              value={watchBotAccountMoney(job.account.total_equity, job.currency)}
            />
            <Metric
              label="가용 현금"
              value={watchBotAccountMoney(job.account.available_cash, job.currency)}
            />
            <Metric
              label="보유 평가"
              value={watchBotAccountMoney(job.account.eval_amount, job.currency)}
            />
            <Metric label="보유 종목" value={`${holdings}개`} />
          </div>
          {job.account.note ? (
            <div
              className="ds-caption"
              role="note"
              data-testid="watch-bot-account-note"
              style={{ marginTop: "var(--ds-space-sm)", fontWeight: 700 }}
            >
              {job.account.note}
            </div>
          ) : null}
        </div>
      </div>
      <div className="ds-card">
        <div className="ds-card-head">
          <strong>데이터 연결 상태</strong>
          <span className="ds-caption">
            {job.config.execution_provider ? watchBotStatusLabel(job.config.execution_provider) : "증권사 미지정"} · {job.config.market_session || "세션 미지정"}
          </span>
        </div>
        {benchmarkResolutions.length > 0 ? (
          <p className="ds-caption" style={{ marginBottom: 12 }}>
            비교 기준 · {benchmarkResolutions
              .map(([scope, target]) => `${scope}=${target}`)
              .join(" · ")}
          </p>
        ) : null}
        {eventSources.length === 0 ? (
          <div className="ds-empty">실시간 연결 없음</div>
        ) : (
          <div className="ds-grid-3">
            {eventSources.map(([sourceName, source]) => (
              <div key={sourceName} className="ds-stat">
                <span className="ds-stat-label">{eventSourceDisplayName(sourceName)}</span>
                <strong>{watchBotStatusLabel(source.status)}</strong>
                <span className="ds-caption">{watchBotMessage(source.message)}</span>
                <span className="ds-caption">
                  {formatDateTime(source.updated_at)} · 재연결 {source.reconnects}회
                  {source.rejected_frames > 0 ? ` · 거부 ${source.rejected_frames}건` : ""}
                </span>
              </div>
            ))}
          </div>
        )}
      </div>
      <div className="ds-card">
        <div className="ds-card-head">
          <strong>자산곡선</strong>
          <span className="ds-caption">{curve.length}개 포인트</span>
        </div>
        {curve.length < 2 ? (
          <div className="ds-empty">자산곡선 표본이 부족합니다.</div>
        ) : (
          <svg
            viewBox="0 0 100 44"
            preserveAspectRatio="none"
            style={{ width: "100%", height: 160 }}
          >
            <path
              d={path}
              fill="none"
              stroke="var(--ds-primary)"
              strokeWidth="1.6"
              vectorEffect="non-scaling-stroke"
            />
          </svg>
        )}
      </div>
      <div className="ds-card">
        <div className="ds-card-head">
          <strong>위험 한도 사용률</strong>
          <span className="ds-caption">100%면 한도 도달</span>
        </div>
        {risks.length === 0 ? (
          <div className="ds-empty">설정된 위험 한도가 없습니다.</div>
        ) : (
          <div className="ds-grid-4">
            {risks.map((risk) => (
              <Metric
                key={risk.key}
                label={risk.label}
                value={`${risk.value.toFixed(1)} / ${risk.limit}${risk.unit}`}
                hint={`${Math.round(risk.ratio * 100)}% · ${RISK_SEVERITY_LABEL[risk.severity]}${riskSourceLabel(risk.source) ? ` · ${riskSourceLabel(risk.source)}` : ""}`}
              />
            ))}
          </div>
        )}
      </div>
    </div>
  );
}

function Stocks({ job, mobile, refresh }: { job: WatchBotPersistedJob; mobile: boolean; refresh: () => Promise<unknown> }) {
  const [rebaseCode, setRebaseCode] = useState<string | null>(null);
  const [reason, setReason] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const rebase = async () => {
    if (!rebaseCode || !reason.trim()) return;
    setBusy(true); setError("");
    try {
      await rebaseWatchBotProtection(WATCH_BOT_WORKSPACE_KIND, job.config.id, rebaseCode, reason);
      setRebaseCode(null); setReason(""); await refresh();
    } catch (e) { setError(watchBotErrorMessage(e, "기준 변경 실패")); }
    finally { setBusy(false); }
  };
  return (
    <div className="ds-card ds-card--flush">
      <div className="ds-card-head">
        <strong>감시 종목 · {job.stocks.length}</strong>
        <span className="ds-caption">포지션·신호·주문 상태</span>
      </div>
      {rebaseCode && <div className="ds-card">
        <strong>{rebaseCode} 보호 추적 재기준</strong>
        <p className="ds-caption">확보 가능한 첫 완성봉부터 추적합니다. 건너뛴 구간은 처리하지 않으며 기존 고점·보호선·래치는 유지합니다.</p>
        <label>재기준 사유<input className="ds-input" value={reason} onChange={e => setReason(e.target.value)} /></label>
        <button className="ds-btn ds-btn--secondary" disabled={busy} onClick={() => setRebaseCode(null)}>취소</button>
        <button className="ds-btn ds-btn--primary" disabled={busy || !reason.trim()} onClick={() => void rebase()}>재기준 적용</button>
        {error && <p role="alert">{error}</p>}
      </div>}
      <div className={mobile ? "ds-watchbot-card-list" : "ds-table-scroll"}>
        <table className={mobile ? "ds-watchbot-card-table ds-watchbot-stock-card-table" : "ds-table"}>
          <thead>
            <tr>
              <th>종목</th>
              <th>신호</th>
              <th className="ds-t-right">최근가</th>
              <th className="ds-t-right">전략 수량</th>
              <th className="ds-t-right">평가손익</th>
              <th>보호 추적</th>
              <th>오늘 매수 횟수</th>
              <th>주문·보류</th>
            </tr>
          </thead>
          <tbody>
            {job.stocks.length === 0 ? (
              <tr>
                <td colSpan={8} className="ds-empty">
                  감시 종목이 없습니다.
                </td>
              </tr>
            ) : (
              job.stocks.map((stock) => (
                <tr key={stock.code}>
                  <td data-label="종목">
                    <Link
                      href={`/watch-bot/jobs/${encodeURIComponent(job.config.id)}/stocks/${encodeURIComponent(stock.code)}`}
                    >
                      <strong>{stock.name}</strong> · {stock.code}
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
                  <td data-label="최근가" className="ds-t-right">{formatMoney(stock.last_price, job.currency)}</td>
                  <td data-label="전략 수량" className="ds-t-right">
                    {formatCount(stock.strategy_qty)}
                    <div className="ds-caption">평단 {formatMoney(stock.strategy_avg_entry_price, job.currency)}</div>
                  </td>
                  <td data-label="평가손익" className="ds-t-right">
                    {formatSignedMoney(stock.strategy_unrealized_pnl, job.currency)}
                  </td>
                  <td data-label="보호 추적">
                    고점 {formatMoney(stock.protect?.peak, job.currency)} · 청산 기준 {formatMoney(stock.protect?.exit_level, job.currency)}
                    <div className="ds-caption">추적 {stock.protect?.trail_armed ? "활성" : "대기"} · 수익 보호 {stock.protect?.protect_armed ? "활성" : "대기"} · 청산 잠금 {stock.protect?.latched ? "켜짐" : "꺼짐"}</div>
                  </td>
                  <td data-label="오늘 매수 횟수">
                    확정 {stock.daily_buys?.date === job.runtime.daily_buy_date ? stock.daily_buys?.confirmed_ids.length ?? 0 : 0} / 예약 {Object.values(stock.daily_buys?.reserved_ids ?? {}).filter(date => date === job.runtime.daily_buy_date).length} / 한도 {job.runtime.max_daily_buys_per_symbol ?? "없음"}
                    <div className="ds-caption">{job.runtime.daily_buy_date ?? "거래일 확인 중"}</div>
                  </td>
                  <td data-label="주문·보류">
                    {watchBotStatusLabel(stock.last_order_status)}
                    <div className="ds-caption">
                      {watchBotStatusLabel(stock.current_regime)}
                      {stock.protect?.gap && <div>보호 주문 상태를 확인하지 못했습니다</div>}
                      <WatchBotBrokerStopProtection
                        state={stock.broker_stop_protection}
                        ownershipMismatch={job.ownership?.positions?.[stock.code]?.diagnostic?.mismatch_status === "confirmed"}
                        activeStop={{
                          order_no: stock.broker_stop_order_no,
                          trigger_price: stock.broker_stop_trigger_price,
                          limit_price: stock.broker_stop_limit_price,
                          trigger_source: stock.broker_stop_trigger_source,
                        }}
                      />
                      {job.ownership?.positions?.[stock.code]?.diagnostic?.mismatch_status === "confirmed" && <div>계좌 불일치: 자동 주문 보류</div>}
                      {job.runtime.buy_halt && <div>매수 보류 · {watchBotMessage(job.runtime.buy_halt.reason)}</div>}
                      {stock.last_order_message && <div>{watchBotMessage(stock.last_order_message)}</div>}
                      {stock.protect?.gap && <button className="ds-btn ds-btn--secondary" onClick={() => { setRebaseCode(stock.code); setReason(""); setError(""); }}>보호 추적 재기준</button>}

                    </div>
                  </td>
                </tr>
              ))
            )}
          </tbody>
        </table>
      </div>
    </div>
  );
}

function Settings({
  job,
  controller,
}: {
  job: WatchBotPersistedJob;
  controller: ReturnType<typeof useWatchBotWorkspaceController>;
}) {
  const [seed, setSeed] = useState(() => ({
    key: 0,
    updatedAt: job.config.updated_at,
  }));
  const changed = seed.updatedAt !== job.config.updated_at;
  const sizingOverrideText = watchBotSizingOverrideNotice(
    controller.dashboard?.jobs.find((summary) => summary.id === job.config.id)
      ?.effective_policy,
  );
  const reload = () =>
    setSeed((current) => ({
      key: current.key + 1,
      updatedAt: job.config.updated_at,
    }));
  return (
    <div className="ds-stack">
      {changed ? (
        <div className="ds-card" style={{ borderColor: "var(--ds-warning)" }}>
          <div className="ds-card-head">
            <div>
              <strong>서버 설정이 변경되었습니다.</strong>
              <p className="ds-caption">
                편집 중 입력은 유지했습니다. 명시적으로 다시 불러오면 서버
                값으로 덮어씁니다.
              </p>
            </div>
            <button
              type="button"
              className="ds-btn ds-btn--sm ds-btn--utility"
              onClick={reload}
            >
              서버 설정 다시 불러오기
            </button>
          </div>
        </div>
      ) : null}
      {sizingOverrideText ? (
        <div className="ds-card" role="note" style={{ color: "var(--ds-warning)" }}>
          {sizingOverrideText}
        </div>
      ) : null}
      <div className="ds-card">
        <WatchBotJobForm
          key={`${job.config.id}:${seed.key}`}
          kind={controller.kind}
          config={job.config}
          effectivePolicy={
            controller.dashboard?.jobs.find(
              (summary) => summary.id === job.config.id,
            )?.effective_policy ?? null
          }
          busy={Boolean(controller.state.busy)}
          liveConfirmed={controller.liveConfirmed}
          onLiveConfirmed={controller.setLiveConfirmed}
          onCancel={controller.resetLiveConfirmation}
          onSave={async (request, runAfterSave) => {
            await controller.saveJob(
              request,
              runAfterSave || job.runtime.status === "running",
            );
          }}
          hasPersistedPendingOrder={job.fills.some(
            (fill) =>
              !fill.dry_run &&
              Boolean(fill.client_intent_id) &&
              (fill.submitted_quantity ?? 0) > 0 &&
              (fill.remaining_quantity ?? 0) > 0 &&
              !["filled", "cancelled", "partial_cancelled", "rejected"].includes(
                fill.reconciliation_status ?? "",
              ),
          )}
        />
      </div>
    </div>
  );
}

function Events({ events, mobile }: { events: WatchBotEvent[]; mobile: boolean }) {
  const [level, setLevel] = useState("all");
  const [kind, setKind] = useState("all");
  const [stock, setStock] = useState("all");
  const levels = [...new Set(events.map((event) => event.level))].sort();
  const kinds = [...new Set(events.map((event) => event.kind))].sort();
  const stocks = [
    ...new Set(
      events
        .map((event) => event.stock_code)
        .filter((value): value is string => Boolean(value)),
    ),
  ].sort();
  const filtered = events.filter(
    (event) =>
      (level === "all" || event.level === level) &&
      (kind === "all" || event.kind === kind) &&
      (stock === "all" || event.stock_code === stock),
  );
  return (
    <div className="ds-card ds-card--flush">
      <div className="ds-card-head ds-watchbot-events-head">
        <strong>
          이벤트 · {filtered.length}/{events.length}
        </strong>
        <div className="ds-row ds-watchbot-event-filters">
          <select
            className="ds-select"
            value={level}
            onChange={(event) => setLevel(event.target.value)}
          >
            <option value="all">전체 레벨</option>
            {levels.map((value) => (
              <option key={value} value={value}>{watchBotStatusLabel(value)}</option>
            ))}
          </select>
          <select
            className="ds-select"
            value={kind}
            onChange={(event) => setKind(event.target.value)}
          >
            <option value="all">전체 종류</option>
            {kinds.map((value) => (
              <option key={value} value={value}>{watchBotStatusLabel(value)}</option>
            ))}
          </select>
          <select
            className="ds-select"
            value={stock}
            onChange={(event) => setStock(event.target.value)}
          >
            <option value="all">전체 종목</option>
            {stocks.map((value) => (
              <option key={value}>{value}</option>
            ))}
          </select>
        </div>
      </div>
      <div className={mobile ? "ds-watchbot-card-list" : "ds-table-scroll"}>
        <table className={mobile ? "ds-watchbot-card-table ds-watchbot-event-card-table" : "ds-table"}>
          <thead>
            <tr>
              <th>시각</th>
              <th>레벨</th>
              <th>종류</th>
              <th>종목</th>
              <th>메시지</th>
              <th>주문</th>
            </tr>
          </thead>
          <tbody>
            {filtered.length === 0 ? (
              <tr>
                <td colSpan={6} className="ds-empty">
                  조건에 맞는 이벤트가 없습니다.
                </td>
              </tr>
            ) : (
              filtered.map((event) => (
                <tr key={event.id}>
                  <td data-label="시각">{formatDateTime(event.timestamp)}</td>
                  <td data-label="레벨">
                    <span className="ds-badge ds-badge--muted">
                      {watchBotStatusLabel(event.level)}
                    </span>
                  </td>
                  <td data-label="종류">{watchBotStatusLabel(event.kind)}</td>
                  <td data-label="종목">{event.stock_name ?? event.stock_code ?? "—"}</td>
                  <td data-label="메시지">{watchBotMessage(event.message)}</td>
                  <td data-label="주문">{event.order_id ?? "—"}</td>
                </tr>
              ))
            )}
          </tbody>
        </table>
      </div>
    </div>
  );
}

export function WatchBotJobPage({ jobId }: { jobId: string }) {
  return <JobDetail key={jobId} jobId={jobId} />;
}

function JobDetail({ jobId }: { jobId: string }) {
  const liveOrders = useLiveOrders();
  const [theme, toggleTheme] = useDsTheme();
  const viewportMode = useViewportMode();
  const router = useRouter();
  const params = useSearchParams();
  const requested = params.get("tab");
  const tab: Tab = TABS.includes(requested as Tab)
    ? (requested as Tab)
    : "overview";
  const controller = useWatchBotWorkspaceController(
    WATCH_BOT_WORKSPACE_KIND,
    jobId,
  );
  const [pendingDryAction, setPendingDryAction] = useState<PendingDryAction | null>(null);
  const [confirmation, setConfirmation] = useState<JobConfirmation | null>(null);
  const confirmationSheet = useSheetHistory("watchbot-job-confirm");
  const job = controller.selectedDetail?.config.id === jobId ? controller.selectedDetail : null;
  const missingJob = controller.state.phase === "ready" && !controller.state.stale && !controller.dashboard?.jobs.some((item) => item.id === jobId);
  const sessionBlockReason = watchBotPersistedSessionBlockReason(
    job?.config.market_session,
  );
  const status = watchBotSyncLabel(controller.state.phase, controller.state.stale, controller.state.syncedAt);
  const selectTab = (next: Tab) =>
    router.replace(`/watch-bot/jobs/${encodeURIComponent(jobId)}?tab=${next}`, {
      scroll: false,
    });
  const isLive = controller.kind === "live-order";
  const running = job?.runtime.status === "running";
  const requestConfirmation = (request: JobConfirmation) => {
    setConfirmation(request);
    confirmationSheet.openSheet();
  };
  const acceptConfirmation = () => {
    const action = confirmation?.action;
    setConfirmation(null);
    confirmationSheet.closeSheet();
    action?.();
  };
  const requestJobAction = (action: "start" | "stop" | "run-now") => {
    if (viewportMode === "mobile" && !isLive && (action === "start" || action === "run-now")) {
      setPendingDryAction({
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
    if (pending) void controller.runAction(jobId, pending.action).catch(() => undefined);
  };

  return (
    <BoardShell
      title={job?.config.name ?? "워치봇 작업 상세"}
      subtitle={`${isLive ? "실전" : "모의"} · ${jobId}`}
      active="/watch-bot"
      market={watchBotMarket(job?.currency)}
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
      <p className="ds-caption ds-board-status-inline" role="status">{status}</p>
      {isLive && liveOrders.message ? <p className="ds-hint" role="status">{liveOrders.message}</p> : null}
      <div className="ds-card">
        <div className="ds-card-head ds-watchbot-job-head">
          <div>
            <Link href="/watch-bot" className="ds-row ds-caption">
              <ArrowLeft className="ds-icon ds-icon--sm" /> 워크스페이스
            </Link>
            <div className="ds-row" style={{ marginTop: 6 }}>
              <span
                className={`ds-dot ${running ? "ds-dot--live" : "ds-dot--idle"}`}
              />
              <strong className="ds-data-lg">
                {job?.config.strategy_name ?? (missingJob ? "잡 없음" : "작업 상세")}
              </strong>
              {job?.runtime.recovery_note ? (
                <span className="ds-badge ds-badge--muted">
                  복구 {watchBotMessage(job.runtime.recovery_note)}
                </span>
              ) : null}
            </div>
          </div>
          <div className="ds-row ds-watchbot-job-actions">
            <button
              type="button"
              className="ds-btn ds-btn--sm ds-btn--utility"
              disabled={Boolean(controller.state.busy)}
              onClick={() => void controller.refresh(false)}
            >
              <RefreshCw className="ds-icon ds-icon--sm" /> 새로고침
            </button>
            {job ? (
              <>
                {isLive ? (
                  <label className="ds-row ds-caption ds-watchbot-live-confirm">
                    <input
                      type="checkbox"
                      checked={controller.liveConfirmed}
                      onChange={(event) =>
                        controller.setLiveConfirmed(event.target.checked)
                      }
                    />{" "}
                    실계좌 확인
                  </label>
                ) : null}
                {running ? (
                  <button
                    type="button"
                    className="ds-btn ds-btn--sm ds-btn--utility"
                    onClick={() => requestJobAction("stop")}
                  >
                    <Pause className="ds-icon ds-icon--sm" /> 정지
                  </button>
                ) : (
                  <button
                    type="button"
                    className="ds-btn ds-btn--sm ds-btn--primary"
                    disabled={
                      Boolean(sessionBlockReason) ||
                      (isLive && !liveOrders.enabled) ||
                      (isLive && !controller.liveConfirmed)
                    }
                    onClick={() => requestJobAction("start")}
                  >
                    <Play className="ds-icon ds-icon--sm" /> 시작
                  </button>
                )}
                <button
                  type="button"
                  className="ds-btn ds-btn--sm ds-btn--utility"
                  disabled={
                    Boolean(sessionBlockReason) ||
                      (isLive && !liveOrders.enabled) ||
                    (isLive && !controller.liveConfirmed)
                  }
                  onClick={() => requestJobAction("run-now")}
                >
                  <Zap className="ds-icon ds-icon--sm" /> 즉시 실행
                </button>
                <button
                  type="button"
                  className="ds-icon-btn"
                  title="삭제"
                  onClick={() => {
                    requestConfirmation({
                      title: "워치봇 작업 삭제",
                      description: `'${job.config.name}'을 삭제할까요?`,
                      confirmLabel: "삭제",
                      action: () => void controller
                        .runAction(jobId, "delete")
                        .then(() => router.push("/watch-bot"))
                        .catch(() => undefined),
                    });
                  }}
                >
                  <Trash2 className="ds-icon ds-icon--sm" />
                </button>
              </>
            ) : null}
            {pendingDryAction ? (
              <div className="ds-watchbot-inline-confirm" role="group" aria-label="모의 작업 확인">
                <span>{pendingDryAction.label}</span>
                <button type="button" className="ds-btn ds-btn--sm ds-btn--primary" onClick={acceptDryAction}>실행</button>
                <button type="button" className="ds-btn ds-btn--sm ds-btn--utility" onClick={() => setPendingDryAction(null)}>취소</button>
              </div>
            ) : null}
          </div>
        </div>
      </div>
      {job && sessionBlockReason ? (
        <div
          className="ds-card ds-data-sm"
          style={{ color: "var(--ds-danger)", borderColor: "var(--ds-danger)", overflowWrap: "anywhere" }}
        >
          수정 필요 · {sessionBlockReason}
        </div>
      ) : null}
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
      <div className="ds-row" role="tablist" style={{ flexWrap: "wrap" }}>
        {TABS.map((item) => (
          <button
            key={item}
            type="button"
            role="tab"
            aria-selected={tab === item}
            className={`ds-btn ${tab === item ? "ds-btn--primary" : "ds-btn--utility"}`}
            onClick={() => selectTab(item)}
          >
            {TAB_LABEL[item]}
          </button>
        ))}
      </div>
      {!job ? (
        <div className="ds-card">
          <div className="ds-empty">
            {missingJob ? "잡 없음" : controller.state.phase === "failed"
              ? "작업 상세 조회 실패"
              : "작업 상세를 불러오는 중입니다."}
          </div>
        </div>
      ) : tab === "overview" ? (
        <Overview
          job={job}
          effectivePolicy={
            controller.dashboard?.jobs.find((summary) => summary.id === job.config.id)
              ?.effective_policy ?? null
          }
        />
      ) : tab === "stocks" ? (
        <Stocks job={job} mobile={viewportMode === "mobile"} refresh={() => controller.refresh(true, true)} />
      ) : tab === "analytics" ? (
        <WatchBotAnalyticsPanel job={job} />
      ) : tab === "settings" ? (
        <Settings job={job} controller={controller} />
      ) : (
        <Events events={job.events} mobile={viewportMode === "mobile"} />
      )}
      {viewportMode === "desktop" && confirmationSheet.open && confirmation ? (
        <Dialog title={confirmation.title} onClose={confirmationSheet.closeSheet}>
          <p>{confirmation.description}</p>
          <div className="ds-row">
            <button type="button" className="ds-btn ds-btn--utility" onClick={confirmationSheet.closeSheet}>취소</button>
            <button type="button" className="ds-btn ds-btn--danger" onClick={acceptConfirmation}>{confirmation.confirmLabel}</button>
          </div>
        </Dialog>
      ) : null}
      <DsConfirmSheet
        open={viewportMode === "mobile" && confirmationSheet.open && Boolean(confirmation)}
        title={confirmation?.title ?? "조작 확인"}
        description={confirmation?.description}
        variant="danger"
        confirmLabel={confirmation?.confirmLabel ?? "확인"}
        cancelLabel="취소"
        onConfirm={acceptConfirmation}
        onClose={confirmationSheet.closeSheet}
      />
    </BoardShell>
  );
}
