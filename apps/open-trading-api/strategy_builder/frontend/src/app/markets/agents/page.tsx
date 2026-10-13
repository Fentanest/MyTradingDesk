"use client";

/**
 * TradingAgents 정식 실행 보드.
 *
 * 실행 옵션은 업스트림 `/api/meta`를 매 회차 목록과 함께 읽는다. 모델 ID와
 * 공급자 구성을 프론트에 복사하지 않으며, 모든 쓰기는 live 응답일 때만 연다.
 * mutation용 operator token은 이 컴포넌트 메모리에만 두고 저장소에는 쓰지 않는다.
 * 목록은 작은 요약 DTO로 폴링하고 선택한 한 건만 상세 조회한다. 목록마다 모든
 * 상세를 다시 가져오는 N+1 방식은 대형 보고서가 UI를 멈추게 하므로 기각했다.
 */

import { useCallback, useEffect, useMemo, useState } from "react";
import { Bot, RefreshCw, Search } from "@/generated/frontend-shared/ui/icons";
import { BoardShell } from "@/components/board/BoardShell";
import { MobileDataCard } from "@/components/ui";
import { useDsTheme } from "@/components/board/use-ds-theme";
import { useViewportMode } from "@/hooks/useViewportMode";
import { DeskResizable } from "@/components/markets/shared/desk";
import {
  cancelTradingAgentsRun,
  createTradingAgentsRun,
  createTradingAgentsWatchJob,
  ALPHA_QUOTA_TOOLTIP,
  formatSecRecoveryStatus,
  getTradingAgentsAlphaQuota,
  getTradingAgentsHealth,
  getTradingAgentsMeta,
  getTradingAgentsRun,
  listTradingAgentsRuns,
  lookupTradingAgentsReports,
  requeueTradingAgentsRun,
  tradingAgentsAgentReportDocxPath,
  tradingAgentsReportDocxPath,
  tradingAgentsReportHtmlPath,
  tradingAgentsReportMarkdownPath,
  tradingAgentsSectionReportDocxPath,
  tradingAgentsStructuredReportPath,
  type TradingAgentsCreateRunRequest,
  type TradingAgentsHealthResponse,
  type TradingAgentsAlphaQuotaResponse,
  type TradingAgentsMetaResponse,
  type TradingAgentsReportItem,
  type TradingAgentsRun,
  type TradingAgentsRunSummary,
  type TradingAgentsWatchJobRequest,
} from "@/lib/api/trading-agents";
import { formatSyncTime, useLiveBoard } from "@/lib/boards/live-boards";
import { AGENT_TEAMS, MOCK_LOOKUP_ITEMS, MOCK_RUNS } from "./mocks";
import { alphaQuotaNotice } from "./agents-display";
import { OperatorAuthDialog } from "./OperatorAuthDialog";
import { formatNumber, formatKstTimestamp } from "@/generated/frontend-shared/utils/desk-format";

const RUN_STATUS_META: Record<string, { label: string; tone: string }> = {
  queued: { label: "대기", tone: "ds-badge--muted" },
  running: { label: "실행중", tone: "ds-badge--solid" },
  completed: { label: "완료", tone: "ds-badge--up" },
  failed: { label: "실패", tone: "ds-badge--down" },
  cancelled: { label: "취소", tone: "ds-badge--muted" },
};

const AGENT_STATUS_META: Record<string, { label: string; tone: string }> = {
  pending: { label: "대기", tone: "ds-badge--muted" },
  in_progress: { label: "진행중", tone: "ds-badge--solid" },
  completed: { label: "완료", tone: "ds-badge--up" },
};

function statusBadge(status: string, agents = false) {
  const table = agents ? AGENT_STATUS_META : RUN_STATUS_META;
  const meta = table[status] ?? { label: status, tone: "ds-badge--muted" };
  return <span className={`ds-badge ${meta.tone}`}>{meta.label}</span>;
}

function signalBadge(signal?: string | null) {
  if (!signal) return <span style={{ color: "var(--ds-ink-faint)" }}>—</span>;
  const value = signal.toLowerCase();
  const tone = /over|buy|bull|long|매수/.test(value)
    ? "ds-badge--up"
    : /under|sell|bear|short|매도/.test(value)
      ? "ds-badge--down"
      : "ds-badge--muted";
  return <span className={`ds-badge ${tone}`}>{signal}</span>;
}

function fmtDateTime(iso?: string | null): string {
  if (!iso) return "—";
  return formatKstTimestamp(iso, { date: true });
}

function fmtDuration(start?: string | null, end?: string | null): string | null {
  if (!start || !end) return null;
  const milliseconds = Date.parse(end) - Date.parse(start);
  if (!Number.isFinite(milliseconds) || milliseconds < 0) return null;
  const seconds = Math.round(milliseconds / 1000);
  return seconds >= 60 ? `${Math.floor(seconds / 60)}분 ${seconds % 60}초` : `${seconds}초`;
}

function fmtInt(value?: number | null): string {
  return typeof value === "number" ? formatNumber(value) : "—";
}

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

type DataSource = "loading" | "live" | "mock";

interface AgentsBundle {
  runs: TradingAgentsRunSummary[];
  health: TradingAgentsHealthResponse | null;
  meta: TradingAgentsMetaResponse;
  alphaQuota: TradingAgentsAlphaQuotaResponse | null;
}

const NO_RUNS: TradingAgentsRunSummary[] = [];

interface LookupState {
  ticker: string | null;
  status: "idle" | "loading" | "live" | "mock";
  items: TradingAgentsReportItem[];
  queriedTicker: string | null;
}

interface FormState {
  ticker: string;
  analysisDate: string;
  marketProfile: string;
  language: string;
  customLanguage: string;
  analysts: string[];
  depth: number;
  provider: string;
  backendUrl: string;
  quickModel: string;
  customQuickModel: string;
  deepModel: string;
  customDeepModel: string;
  checkpointEnabled: boolean;
  clearCheckpoints: boolean;
  googleThinkingLevel: string;
  openaiReasoningEffort: string;
  anthropicEffort: string;
}

type MutationKind = "create" | "cancel" | "requeue" | "watch-job";

interface MutationState {
  busy: MutationKind | null;
  message: string | null;
  error: string | null;
  watch: {
    dry: boolean;
    live: boolean;
    executionProvider: TradingAgentsWatchJobRequest["execution_provider"];
    quantity: number;
  };
}

function buildInitialForm(meta: TradingAgentsMetaResponse): FormState | null {
  const provider = meta.providers[0];
  if (!provider) return null;
  return {
    ticker: "005930.KS",
    analysisDate: meta.defaults.analysis_date,
    marketProfile: meta.defaults.market_profile,
    language: meta.defaults.output_language,
    customLanguage: "",
    analysts: meta.analysts.map((item) => item.value),
    depth: meta.defaults.research_depth,
    provider: provider.provider,
    backendUrl: provider.backend_url ?? "",
    quickModel: provider.models.quick[0]?.value ?? "",
    customQuickModel: "",
    deepModel: provider.models.deep[0]?.value ?? "",
    customDeepModel: "",
    checkpointEnabled: meta.defaults.checkpoint_enabled,
    clearCheckpoints: false,
    googleThinkingLevel: "high",
    openaiReasoningEffort: "medium",
    anthropicEffort: "high",
  };
}

const POLL_MS = 15_000;
const ACTIVE_DETAIL_POLL_MS = 2_000;

export default function AgentsBoardPage() {
  const [theme, toggleTheme] = useDsTheme();
  const viewportMode = useViewportMode();
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [selectedDetail, setSelectedDetail] = useState<TradingAgentsRun | null>(null);
  const [detailError, setDetailError] = useState<string | null>(null);
  const [lookup, setLookup] = useState<LookupState>({
    ticker: null,
    status: "idle",
    items: [],
    queriedTicker: null,
  });
  const [form, setForm] = useState<FormState | null>(null);
  const [operatorToken, setOperatorToken] = useState("");
  const [authDialogOpen, setAuthDialogOpen] = useState(false);
  const [mutation, setMutation] = useState<MutationState>({
    busy: null,
    message: null,
    error: null,
    watch: { dry: true, live: false, executionProvider: "kis", quantity: 1 },
  });

  const board = useLiveBoard<AgentsBundle>({
    load: async () => {
      const [runsResult, healthResult, metaResult, alphaQuotaResult] = await Promise.allSettled([
        listTradingAgentsRuns(),
        getTradingAgentsHealth(),
        getTradingAgentsMeta(),
        getTradingAgentsAlphaQuota(),
      ]);
      if (runsResult.status !== "fulfilled" || !Array.isArray(runsResult.value)) {
        throw new Error("실행 목록 응답 없음");
      }
      if (metaResult.status !== "fulfilled" || !Array.isArray(metaResult.value.providers)) {
        throw new Error("실행 옵션 메타데이터 응답 없음");
      }
      return {
        runs: runsResult.value,
        health: healthResult.status === "fulfilled" ? healthResult.value : null,
        meta: metaResult.value,
        alphaQuota: alphaQuotaResult.status === "fulfilled" ? alphaQuotaResult.value : null,
      };
    },
    intervalMs: POLL_MS,
    retryMs: POLL_MS,
  });

  const source: DataSource = board.data ? "live" : board.error ? "mock" : "loading";
  const runs = board.data ? board.data.runs : source === "mock" ? MOCK_RUNS : NO_RUNS;
  const health = board.data?.health ?? null;
  const meta = board.data?.meta ?? null;
  const alphaQuota = board.data?.alphaQuota ?? null;
  const { refresh: refreshBoard } = board;

  useEffect(() => {
    if (!form && meta) setForm(buildInitialForm(meta));
  }, [form, meta]);

  const selectedSummary = selectedId
    ? runs.find((run) => run.run_id === selectedId) ?? null
    : null;
  const effectiveSelectedId = selectedSummary?.run_id ?? null;
  const selected = useMemo(
    () =>
      selectedSummary
        ? ({
            ...(selectedDetail?.run_id === selectedSummary.run_id ? selectedDetail : {}),
            ...selectedSummary,
          } as TradingAgentsRun)
        : null,
    [selectedDetail, selectedSummary],
  );
  const formProvider = meta?.providers.find((item) => item.provider === form?.provider) ?? null;

  useEffect(() => {
    if (source !== "live" || !effectiveSelectedId) {
      setSelectedDetail(null);
      setDetailError(null);
      return;
    }
    let active = true;
    setDetailError(null);
    const loadDetail = () => {
      if (document.visibilityState !== "visible") return;
      void getTradingAgentsRun(effectiveSelectedId)
        .then((detail) => {
          if (active) setSelectedDetail(detail);
        })
        .catch((error) => {
          if (active) setDetailError(errorMessage(error));
        });
    };
    loadDetail();
    const timer = ["queued", "running"].includes(selectedSummary?.status ?? "")
      ? window.setInterval(loadDetail, ACTIVE_DETAIL_POLL_MS)
      : null;
    return () => {
      active = false;
      if (timer != null) window.clearInterval(timer);
    };
  }, [effectiveSelectedId, selectedSummary?.status, source]);

  const statusCounts = useMemo(() => {
    const counts: Record<string, number> = {};
    for (const run of runs) counts[run.status] = (counts[run.status] ?? 0) + 1;
    return counts;
  }, [runs]);

  const agentGroups = useMemo(() => {
    const statuses = selected?.agent_status ?? {};
    const seen = new Set<string>();
    const groups = AGENT_TEAMS.map((team) => ({
      team: team.team,
      agents: team.agents
        .filter((agent) => agent in statuses)
        .map((agent) => {
          seen.add(agent);
          return { name: agent, status: String(statuses[agent]) };
        }),
    })).filter((team) => team.agents.length > 0);
    const extras = Object.keys(statuses).filter((agent) => !seen.has(agent));
    if (extras.length) {
      groups.push({
        team: "기타",
        agents: extras.map((agent) => ({ name: agent, status: String(statuses[agent]) })),
      });
    }
    return groups;
  }, [selected]);

  const defaultLookupTicker = useMemo(() => {
    const completed = runs
      .filter((run) => run.status === "completed")
      .sort((a, b) => (b.completed_at ?? "").localeCompare(a.completed_at ?? ""));
    return completed[0]?.ticker ?? runs[0]?.ticker ?? "";
  }, [runs]);
  const lookupTicker = lookup.ticker ?? defaultLookupTicker;

  const runLookup = useCallback(async (ticker: string) => {
    const query = ticker.trim();
    if (!query) return;
    setLookup((previous) => ({ ...previous, status: "loading" }));
    try {
      const response = await lookupTradingAgentsReports({ ticker: query, limit: 3 });
      setLookup((previous) => ({
        ...previous,
        status: "live",
        items: response.items,
        queriedTicker: query,
      }));
    } catch {
      const normalized = query.toUpperCase();
      const filtered = MOCK_LOOKUP_ITEMS.filter(
        (item) =>
          item.ticker.toUpperCase().includes(normalized) ||
          item.ticker_aliases.some((alias) => alias.toUpperCase().includes(normalized)),
      );
      setLookup((previous) => ({
        ...previous,
        status: "mock",
        items: filtered.length ? filtered : MOCK_LOOKUP_ITEMS,
        queriedTicker: query,
      }));
    }
  }, []);

  const setProvider = (providerId: string) => {
    const next = meta?.providers.find((item) => item.provider === providerId);
    if (!next) return;
    setForm((previous) =>
      previous
        ? {
            ...previous,
            provider: next.provider,
            backendUrl: next.backend_url ?? "",
            quickModel: next.models.quick[0]?.value ?? "",
            deepModel: next.models.deep[0]?.value ?? "",
          }
        : previous,
    );
  };

  const toggleAnalyst = (value: string) => {
    setForm((previous) =>
      previous
        ? {
            ...previous,
            analysts: previous.analysts.includes(value)
              ? previous.analysts.filter((analyst) => analyst !== value)
              : [...previous.analysts, value],
          }
        : previous,
    );
  };

  const mutate = useCallback(
    async (kind: MutationKind, action: () => Promise<string>, runId?: string) => {
      setMutation((previous) => ({ ...previous, busy: kind, message: null, error: null }));
      try {
        const message = await action();
        if (runId) setSelectedId(runId);
        setMutation((previous) => ({ ...previous, busy: null, message, error: null }));
        await refreshBoard();
      } catch (error) {
        setMutation((previous) => ({
          ...previous,
          busy: null,
          message: null,
          error: errorMessage(error),
        }));
      }
    },
    [refreshBoard],
  );

  const submitRun = async () => {
    if (!form || !meta || source !== "live") return;
    const token = operatorToken.trim();
    if (!token) {
      setMutation((previous) => ({ ...previous, message: null, error: "운영자 토큰을 입력하세요." }));
      return;
    }
    const quickModel = form.quickModel === "custom" ? form.customQuickModel.trim() : form.quickModel;
    const deepModel = form.deepModel === "custom" ? form.customDeepModel.trim() : form.deepModel;
    const outputLanguage = form.language === "__custom__" ? form.customLanguage.trim() : form.language;
    if (!form.ticker.trim() || !form.analysisDate || !form.analysts.length) {
      setMutation((previous) => ({
        ...previous,
        message: null,
        error: "티커·분석일·애널리스트 한 명 이상을 입력하세요.",
      }));
      return;
    }
    if (!quickModel || !deepModel || !outputLanguage) {
      setMutation((previous) => ({ ...previous, message: null, error: "모델과 출력 언어를 입력하세요." }));
      return;
    }
    if (!window.confirm(`${form.ticker.trim()} 분석을 ${form.provider} 모델로 대기열에 등록할까요? LLM 사용량이 발생합니다.`)) {
      return;
    }
    const payload: TradingAgentsCreateRunRequest = {
      ticker: form.ticker.trim(),
      analysis_date: form.analysisDate,
      analysts: form.analysts,
      research_depth: form.depth,
      llm_provider: form.provider,
      backend_url: form.backendUrl.trim() || null,
      quick_model: quickModel,
      deep_model: deepModel,
      market_profile: form.marketProfile,
      output_language: outputLanguage,
      checkpoint_enabled: form.checkpointEnabled,
      clear_checkpoints: form.clearCheckpoints,
      google_thinking_level: form.provider === "google" ? form.googleThinkingLevel : null,
      openai_reasoning_effort: form.provider === "openai" ? form.openaiReasoningEffort : null,
      anthropic_effort: form.provider === "anthropic" ? form.anthropicEffort : null,
    };
    await mutate("create", async () => {
      const response = await createTradingAgentsRun(payload, token);
      setSelectedId(response.run_id);
      return `분석이 대기열에 등록되었습니다: ${response.run_id}`;
    });
  };

  const cancelSelected = async () => {
    if (!selected || source !== "live") return;
    if (!window.confirm(`${selected.ticker} 분석을 강제 중지할까요?`)) return;
    await mutate(
      "cancel",
      async () => {
        await cancelTradingAgentsRun(selected.run_id, operatorToken.trim());
        return `${selected.ticker} 분석 중지 요청을 반영했습니다.`;
      },
      selected.run_id,
    );
  };

  const requeueSelected = async () => {
    if (!selected || source !== "live") return;
    if (!window.confirm(`${selected.ticker} 분석을 처음부터 다시 대기열에 넣을까요?`)) return;
    await mutate(
      "requeue",
      async () => {
        await requeueTradingAgentsRun(selected.run_id, operatorToken.trim());
        return `${selected.ticker} 분석을 다시 대기열에 넣었습니다.`;
      },
      selected.run_id,
    );
  };

  const createWatchJob = async () => {
    if (!selected || source !== "live") return;
    const quantity = Math.floor(mutation.watch.quantity);
    if (!Number.isFinite(quantity) || quantity < 1) {
      setMutation((previous) => ({
        ...previous,
        message: null,
        error: "회당 수량은 1 이상의 정수여야 합니다.",
      }));
      return;
    }
    const targets: Array<"dry" | "live"> = [];
    if (mutation.watch.dry) targets.push("dry");
    if (mutation.watch.live) targets.push("live");
    if (!targets.length) {
      setMutation((previous) => ({ ...previous, message: null, error: "감시봇 대상 워크스페이스를 선택하세요." }));
      return;
    }
    const warning = mutation.watch.live
      ? "실주문 워크스페이스에도 비활성 잡을 생성합니다. 생성 후 별도 검토와 확인 없이는 시작되지 않습니다. 계속할까요?"
      : "모의 워크스페이스에 잡을 만들고 자동 시작합니다. 계속할까요?";
    if (!window.confirm(warning)) return;
    await mutate(
      "watch-job",
      async () => {
        const response = await createTradingAgentsWatchJob(selected.run_id, {
          targets,
          execution_provider: mutation.watch.executionProvider,
          quantity_per_trade: quantity,
        }, operatorToken.trim());
        const summary = response.results
          .map((result) => `${result.target}: ${result.ok ? "성공" : result.message ?? "실패"}`)
          .join(" · ");
        return `감시봇 잡 생성 결과 — ${summary}`;
      },
      selected.run_id,
    );
  };

  const statusChip =
    source === "live" ? (
      <span className="ds-badge ds-badge--up">
        <span className="ds-dot ds-dot--live" /> 실데이터 · {formatSyncTime(board.syncedAt)}
      </span>
    ) : source === "mock" ? (
      <span className="ds-badge ds-badge--muted">
        <span className="ds-dot ds-dot--warn" /> 샘플 데이터 · 쓰기 잠김
      </span>
    ) : (
      <span className="ds-badge ds-badge--muted">동기화 중…</span>
    );

  const healthOk = board.ok && health?.status === "ok";
  const canCancel = selected?.status === "queued" || selected?.status === "running";
  const canRequeue = selected?.status === "failed" || selected?.status === "cancelled";
  const hasStructuredReport = Boolean(selected?.structured_report_file || selected?.structured_report_url);
  const groupedReports = Object.entries(selected?.report_sections ?? {}).filter(([, report]) => report.markdown);
  const individualReports = Object.entries(selected?.individual_report_sections ?? {}).filter(([, report]) => report.markdown);
  const recentMessages = (selected?.messages ?? selected?.messages_tail ?? []).slice(-20);
  const sourceStatuses = Object.entries(selected?.context_bundle_source_status ?? {}).sort(([left], [right]) => left.localeCompare(right));

  return (
    <BoardShell
      title="TradingAgents"
      subtitle="AI 기반 시장 및 종목 멀티에이전트 분석 보고서"
      active="/markets/agents"
      theme={theme}
      onToggleTheme={toggleTheme}
      status={statusChip}
    >
      <div className="ds-card" data-testid="tradingagents-execution-header">
        <div className="ds-row" style={{ flexWrap: "wrap", gap: "var(--ds-space-sm)" }}>
          <span className="ds-prose-title">AI 분석 현황</span>
          <span className={`ds-badge ${healthOk ? "ds-badge--up" : "ds-badge--down"}`}>
            <span className={`ds-dot ${healthOk ? "ds-dot--live" : "ds-dot--danger"}`} />
            {healthOk ? "게이트웨이 연결됨" : "게이트웨이 응답 없음"}
          </span>
          <span className="ds-data-md" style={{ color: "var(--ds-ink-muted)" }}>
            대기 {statusCounts.queued ?? 0} · 실행중 {statusCounts.running ?? 0} · 완료{" "}
            {statusCounts.completed ?? 0} · 실패 {statusCounts.failed ?? 0} · 취소{" "}
            {statusCounts.cancelled ?? 0}
          </span>
          <div className="ds-topbar-spacer" />
          <span
            className={`ds-badge ${alphaQuota?.rate_limit_detected_at ? "ds-badge--down" : "ds-badge--muted"}`}
            data-testid="alpha-vantage-quota"
            title={ALPHA_QUOTA_TOOLTIP}
            aria-label={`${alphaQuotaNotice(alphaQuota)}. ${ALPHA_QUOTA_TOOLTIP}`}
          >
            {alphaQuotaNotice(alphaQuota)}
          </span>
          <button className="ds-btn ds-btn--utility" type="button" onClick={() => setAuthDialogOpen(true)}>
            {operatorToken.trim() ? "관리자 인증 설정" : "관리자 인증"}
          </button>
          <button className="ds-btn ds-btn--utility" type="button" onClick={() => void refreshBoard()}>
            <RefreshCw className="ds-icon ds-icon--sm" /> 즉시 갱신
          </button>
        </div>
        <p className="ds-hint" style={{ margin: "var(--ds-space-xs) 0 0" }}>
          AI 기반 시장 및 종목 멀티에이전트 분석 보고서
        </p>
        <div className="ds-row" style={{ flexWrap: "wrap", gap: 5, marginTop: 7 }} aria-label="TradingAgents 정보 출처">
          {(meta?.source_catalog ?? []).map((item) => <span key={item.key} className="ds-badge ds-badge--muted" title={`누락 영향: ${item.impact}`}>{item.label}</span>)}
        </div>
        <OperatorAuthDialog open={authDialogOpen} token={operatorToken} onTokenChange={setOperatorToken} onClose={() => setAuthDialogOpen(false)} />
        {mutation.message ? (
          <p className="ds-hint" role="status" style={{ color: "var(--ds-success)", marginBottom: 0 }}>
            {mutation.message}
          </p>
        ) : null}
        {mutation.error ? (
          <p className="ds-hint" role="alert" style={{ color: "var(--ds-danger)", marginBottom: 0 }}>
            {mutation.error}
          </p>
        ) : null}
      </div>

      <DeskResizable storageKey="agents-runs" initial={360} min={180} maxHeight={viewportMode === "mobile" ? "60dvh" : undefined}>
        <div className="ds-card ds-card--flush" style={{ display: "flex", flexDirection: "column" }}>
          <div className="ds-card-head" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)" }}>
            <div className="ds-row">
              <span className="ds-data-lg" style={{ fontWeight: 600 }}>실행 큐 / 내역</span>
              <span className="ds-badge ds-badge--muted">15초 자동 갱신</span>
            </div>
            <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>행 클릭 → 아래 상세 패널</span>
          </div>
          {viewportMode === "mobile" ? (
            <div className="ds-mobile-data-list" data-testid="agents-runs-mobile-cards">
              {runs.length === 0 ? (
                <div className="ds-empty" style={{ margin: "var(--ds-space-md)" }}>{source === "loading" ? "실행 내역을 불러오는 중…" : "실행 내역이 없습니다."}</div>
              ) : runs.map((run) => (
                <MobileDataCard
                  key={run.run_id}
                  title={run.ticker}
                  highlights={[
                    { label: "상태", value: statusBadge(run.status) },
                    { label: "분석일", value: run.analysis_date ?? "—" },
                  ]}
                  details={[
                    { label: "생성", value: fmtDateTime(run.created_at) },
                    { label: "완료", value: run.status === "queued" && run.queue_position != null ? `대기 ${run.queue_position}번` : fmtDateTime(run.completed_at) },
                  ]}
                  onOpen={() => {
                    setSelectedId(run.run_id);
                  }}
                />
              ))}
            </div>
          ) : (
          <div className="ds-table-scroll" style={{ flex: 1, minHeight: 0 }}>
            <table className="ds-table">
              <thead><tr><th>상태</th><th>티커</th><th>분석일</th><th>생성</th><th>완료</th></tr></thead>
              <tbody>
                {runs.length === 0 ? (
                  <tr><td colSpan={5}><div className="ds-empty" style={{ margin: "var(--ds-space-md)" }}>{source === "loading" ? "실행 내역을 불러오는 중…" : "실행 내역이 없습니다."}</div></td></tr>
                ) : runs.map((run) => (
                  <tr
                    key={run.run_id}
                    onClick={() => {
                      setSelectedId(run.run_id);
                    }}
                    style={{ cursor: "pointer", background: selected?.run_id === run.run_id ? "var(--ds-surface-sunken)" : undefined }}
                  >
                    <td>{statusBadge(run.status)}</td>
                    <td><strong>{run.ticker}</strong></td>
                    <td>{run.analysis_date ?? "—"}</td>
                    <td className="ds-data-sm">{fmtDateTime(run.created_at)}</td>
                    <td className="ds-data-sm">{run.status === "queued" && run.queue_position != null ? `대기 ${run.queue_position}번` : fmtDateTime(run.completed_at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          )}
        </div>
      </DeskResizable>

      {selected ? (
        <div className="ds-grid-2">
          <div className="ds-card">
            <div className="ds-row" style={{ flexWrap: "wrap", marginBottom: "var(--ds-space-sm)" }}>
              <span className="ds-prose-title">에이전트 진행</span>
              <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{selected.ticker}</span>
              <details className="ds-data-sm"><summary>실행 정보</summary><span>실행 ID: {selected.run_id}</span></details>
              {statusBadge(selected.status)}
              <div className="ds-topbar-spacer" />
              {canCancel ? <button className="ds-btn ds-btn--sm ds-btn--danger" type="button" disabled={source !== "live" || mutation.busy !== null || !operatorToken.trim()} onClick={() => void cancelSelected()}>강제 중지</button> : null}
              {canRequeue ? <button className="ds-btn ds-btn--sm ds-btn--secondary" type="button" disabled={source !== "live" || mutation.busy !== null || !operatorToken.trim()} onClick={() => void requeueSelected()}>재시작</button> : null}
            </div>
            {agentGroups.length ? (
              <div className={viewportMode === "mobile" ? "" : "ds-table-scroll"}><table className="ds-table"><thead><tr><th>팀</th><th>에이전트</th><th className="ds-t-right">상태</th></tr></thead><tbody>{agentGroups.flatMap((group) => group.agents.map((agent, index) => <tr key={`${group.team}-${agent.name}`}><td className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{index === 0 ? group.team : ""}</td><td>{agent.name}</td><td className="ds-t-right">{statusBadge(agent.status, true)}</td></tr>))}</tbody></table></div>
            ) : <div className="ds-empty">에이전트 진행 정보가 없습니다.</div>}
            {selected.current_report_section ? <p className="ds-hint">현재 작성 구간: {selected.current_report_section}</p> : null}
            {selected.error ? <p className="ds-hint" style={{ color: "var(--ds-danger)" }}>오류: {selected.error}</p> : null}
            {detailError ? <p className="ds-hint" role="alert" style={{ color: "var(--ds-danger)" }}>상세 조회 실패: {detailError}</p> : null}
          </div>

          <div className="ds-card">
            <span className="ds-prose-title">실행 통계 · 산출물</span>
            <div className={viewportMode === "mobile" ? "" : "ds-table-scroll"} style={{ marginTop: "var(--ds-space-sm)" }}><table className="ds-table"><tbody>
              <tr><td>LLM 호출</td><td className="ds-t-right">{fmtInt(selected.stats?.llm_calls)}</td></tr>
              <tr><td>도구 호출</td><td className="ds-t-right">{fmtInt(selected.stats?.tool_calls)}</td></tr>
              <tr><td>입력 / 출력 토큰</td><td className="ds-t-right">{fmtInt(selected.stats?.tokens_in)} / {fmtInt(selected.stats?.tokens_out)}</td></tr>
              <tr><td>소요 시간</td><td className="ds-t-right">{fmtDuration(selected.started_at, selected.completed_at) ?? "—"}</td></tr>
              <tr><td>LLM 구성</td><td className="ds-t-right ds-data-sm">{selected.request?.llm_provider ?? "—"} · {selected.request?.quick_model ?? "—"} / {selected.request?.deep_model ?? "—"}</td></tr>
              <tr><td>컨텍스트 번들</td><td className="ds-t-right ds-data-sm">{selected.context_bundle_status ?? "—"}{selected.context_bundle_summary ? ` (${selected.context_bundle_summary})` : ""}</td></tr>
              <tr><td>SEC 공식 재무</td><td className="ds-t-right ds-data-sm">{formatSecRecoveryStatus(selected.context_bundle_recovery?.sec, fmtDateTime)}</td></tr>
            </tbody></table></div>
            <div className="ds-row" style={{ flexWrap: "wrap", marginTop: "var(--ds-space-sm)" }}>
              {[
                ["통합 Markdown", tradingAgentsReportMarkdownPath(selected.run_id), Boolean(selected.report_file)],
                ["통합 Word", tradingAgentsReportDocxPath(selected.run_id), Boolean(selected.report_docx_file)],
                ["구조화 JSON", tradingAgentsStructuredReportPath(selected.run_id), hasStructuredReport],
                ["HTML 보기", tradingAgentsReportHtmlPath(selected.run_id), Boolean(selected.report_file)],
              ].map(([label, href, available]) => source === "live" && available ? <a key={String(label)} className="ds-btn ds-btn--sm ds-btn--utility" href={String(href)} target="_blank" rel="noreferrer">{label}</a> : <span key={String(label)} className="ds-btn ds-btn--sm ds-btn--utility" style={{ opacity: 0.45, pointerEvents: "none" }}>{label}</span>)}
            </div>
            {selected.current_report_markdown ? <details style={{ marginTop: "var(--ds-space-md)" }}><summary className="ds-link ds-data-sm" style={{ cursor: "pointer" }}>현재 보고서 원문 미리보기</summary><pre className="ds-data-sm" style={{ whiteSpace: "pre-wrap", maxHeight: 280, overflow: "auto" }}>{selected.current_report_markdown.slice(0, 5000)}</pre></details> : null}
            <div style={{ marginTop: "var(--ds-space-sm)" }} aria-label="TradingAgents 수집 진행 로그">
              <strong className="ds-data-sm">수집 진행 로그 · {ACTIVE_DETAIL_POLL_MS / 1000}초 갱신</strong>
              <div className="ds-row" style={{ flexWrap: "wrap", gap: 5, marginTop: 6 }}>
                {sourceStatuses.map(([name, sourceStatus]) => (
                  <span key={name} className={`ds-badge ${["ok", "fresh", "complete", "completed"].includes(sourceStatus) ? "ds-badge--up" : sourceStatus === "partial" ? "ds-badge--warning" : "ds-badge--down"}`}>{name} · {sourceStatus}</span>
                ))}
              </div>
              {recentMessages.length ? <div className="ds-stack" style={{ marginTop: "var(--ds-space-xs)", maxHeight: 300, overflowY: "auto" }}>{recentMessages.map((message, index) => <div className="ds-card ds-card--sunken ds-data-sm" key={`${message.timestamp ?? "message"}-${index}`}><strong style={{ color: message.type === "오류" ? "var(--ds-danger)" : undefined }}>{message.type ?? "message"}</strong> · {message.timestamp ?? ""}<div style={{ whiteSpace: "pre-wrap" }}>{String(message.content ?? "")}</div></div>)}</div> : <div className="ds-empty">수집 로그를 기다리는 중입니다.</div>}
            </div>
          </div>
        </div>
      ) : null}

      {selected && hasStructuredReport ? (
        <div className="ds-card" data-testid="tradingagents-watch-job-panel">
          <div className="ds-row" style={{ flexWrap: "wrap", marginBottom: "var(--ds-space-sm)" }}>
            <Bot className="ds-icon ds-icon--md" />
            <span className="ds-prose-title">보고서 → 감시봇 잡</span>
            <span className="ds-badge ds-badge--muted">매수 트레이드플랜만 생성 가능</span>
          </div>
          <div className="ds-grid-3">
            <div className="ds-field"><span className="ds-label">대상 워크스페이스</span><label className="ds-row ds-data-sm"><input type="checkbox" checked={mutation.watch.dry} onChange={(event) => setMutation((previous) => ({ ...previous, watch: { ...previous.watch, dry: event.target.checked } }))} /> 모의(dry) · 생성 후 자동 시작</label><label className="ds-row ds-data-sm"><input type="checkbox" checked={mutation.watch.live} onChange={(event) => setMutation((previous) => ({ ...previous, watch: { ...previous.watch, live: event.target.checked } }))} /> 실주문(live) · 비활성 생성</label></div>
            <div className="ds-field"><span className="ds-label">실행 브로커</span><select className="ds-select" value={mutation.watch.executionProvider} onChange={(event) => setMutation((previous) => ({ ...previous, watch: { ...previous.watch, executionProvider: event.target.value as TradingAgentsWatchJobRequest["execution_provider"] } }))}><option value="kis">한국투자증권</option><option value="kiwoom">키움증권</option><option value="ls">LS증권</option><option value="toss">토스증권</option></select></div>
            <div className="ds-field"><span className="ds-label">회당 수량</span><input className="ds-input" type="number" min={1} step={1} value={mutation.watch.quantity} onChange={(event) => setMutation((previous) => ({ ...previous, watch: { ...previous.watch, quantity: Number(event.target.value) } }))} /></div>
          </div>
          {mutation.watch.live ? <p className="ds-hint" style={{ color: "var(--ds-danger)" }}>실주문 잡은 비활성 상태로만 생성된다. 워치봇 실전 화면에서 별도 확인 후 시작해야 한다.</p> : null}
          <button className="ds-btn ds-btn--secondary" type="button" disabled={source !== "live" || mutation.busy !== null || !operatorToken.trim()} onClick={() => void createWatchJob()}>{mutation.busy === "watch-job" ? "생성 중…" : "감시봇 잡 생성"}</button>
        </div>
      ) : null}

      {selected && (groupedReports.length || individualReports.length) ? (
        <div className="ds-card">
          <span className="ds-prose-title">구간별 Word 산출물</span>
          <div className="ds-grid-2" style={{ marginTop: "var(--ds-space-sm)" }}>
            <div><p className="ds-label">통합 구간</p><div className="ds-stack">{groupedReports.map(([key, report]) => <div className="ds-card ds-card--sunken" key={key}><div className="ds-row"><strong>{report.title}</strong><div className="ds-topbar-spacer" />{source === "live" && report.docx_file ? <a className="ds-link ds-data-sm" href={tradingAgentsSectionReportDocxPath(selected.run_id, key)} target="_blank" rel="noreferrer">Word</a> : null}</div><p className="ds-prose-sm" style={{ whiteSpace: "pre-wrap" }}>{report.markdown.slice(0, 240)}{report.markdown.length > 240 ? "…" : ""}</p></div>)}</div></div>
            <div><p className="ds-label">에이전트별</p><div className="ds-stack">{individualReports.map(([key, report]) => <div className="ds-card ds-card--sunken" key={key}><div className="ds-row"><strong>{report.title}</strong><div className="ds-topbar-spacer" />{source === "live" && report.docx_file ? <a className="ds-link ds-data-sm" href={tradingAgentsAgentReportDocxPath(selected.run_id, key)} target="_blank" rel="noreferrer">Word</a> : null}</div><p className="ds-prose-sm" style={{ whiteSpace: "pre-wrap" }}>{report.markdown.slice(0, 240)}{report.markdown.length > 240 ? "…" : ""}</p></div>)}</div></div>
          </div>
        </div>
      ) : null}

      <div className="ds-card" data-testid="tradingagents-run-form">
        <div className="ds-row" style={{ flexWrap: "wrap", marginBottom: "var(--ds-space-sm)" }}>
          <span className="ds-prose-title">새 분석 실행</span>
          {meta ? <span className="ds-badge ds-badge--up">분석 모델 선택 가능</span> : <span className="ds-badge ds-badge--muted">분석 옵션 불러오는 중</span>}
        </div>
        {!form || !meta || !formProvider ? <div className="ds-empty">실행 옵션을 불러오지 못해 쓰기를 잠갔습니다. 게이트웨이 연결을 확인하세요.</div> : (
          <form className="ds-stack" onSubmit={(event) => { event.preventDefault(); void submitRun(); }}>
            <div className="ds-grid-3">
              <div className="ds-field"><span className="ds-label">티커</span><input className="ds-input" value={form.ticker} onChange={(event) => setForm({ ...form, ticker: event.target.value })} placeholder="SPY, 000660.KS, BTC-USD" required /></div>
              <div className="ds-field"><span className="ds-label">분석일</span><input className="ds-input" type="date" max={meta.defaults.analysis_date} value={form.analysisDate} onChange={(event) => setForm({ ...form, analysisDate: event.target.value })} required /></div>
              <div className="ds-field"><span className="ds-label">시장 프로파일</span><select className="ds-select" value={form.marketProfile} onChange={(event) => setForm({ ...form, marketProfile: event.target.value })}>{meta.market_profiles.map((item) => <option key={item.value} value={item.value}>{item.label}</option>)}</select></div>
            </div>
            <div className="ds-field"><span className="ds-label">애널리스트 팀</span><div className="ds-row" style={{ flexWrap: "wrap" }}>{meta.analysts.map((analyst) => { const active = form.analysts.includes(analyst.value); return <button key={analyst.value} type="button" onClick={() => toggleAnalyst(analyst.value)} className={`ds-btn ds-btn--sm ${active ? "ds-btn--primary" : "ds-btn--utility"}`}>{analyst.label}</button>; })}</div></div>
            <div className="ds-field"><span className="ds-label">리서치 깊이</span><div className="ds-grid-3">{meta.research_depth_options.map((depth) => { const active = form.depth === depth.value; return <button key={depth.value} type="button" onClick={() => setForm({ ...form, depth: depth.value })} className={`ds-card ${active ? "ds-card--raised" : "ds-card--sunken"}`} style={{ textAlign: "left", cursor: "pointer", borderColor: active ? "var(--ds-primary)" : undefined, padding: "var(--ds-space-sm) var(--ds-space-md)" }}><div className="ds-data-lg" style={{ fontWeight: 600 }}>{depth.label}</div><div className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{depth.description}</div></button>; })}</div></div>
            <div className="ds-grid-3">
              <div className="ds-field"><span className="ds-label">LLM 공급자</span><select className="ds-select" value={form.provider} onChange={(event) => setProvider(event.target.value)}>{meta.providers.map((provider) => <option key={provider.provider} value={provider.provider}>{provider.label}{provider.env_var && !meta.env_status[provider.env_var] ? " · 키 미설정" : ""}</option>)}</select></div>
              <div className="ds-field"><span className="ds-label">빠른 모델</span><select className="ds-select" value={form.quickModel} onChange={(event) => setForm({ ...form, quickModel: event.target.value })}>{formProvider.models.quick.map((model) => <option key={model.value} value={model.value}>{model.label}</option>)}</select>{form.quickModel === "custom" ? <input className="ds-input" value={form.customQuickModel} onChange={(event) => setForm({ ...form, customQuickModel: event.target.value })} placeholder="빠른 모델 ID" /> : null}</div>
              <div className="ds-field"><span className="ds-label">깊은 모델</span><select className="ds-select" value={form.deepModel} onChange={(event) => setForm({ ...form, deepModel: event.target.value })}>{formProvider.models.deep.map((model) => <option key={model.value} value={model.value}>{model.label}</option>)}</select>{form.deepModel === "custom" ? <input className="ds-input" value={form.customDeepModel} onChange={(event) => setForm({ ...form, customDeepModel: event.target.value })} placeholder="깊은 모델 ID" /> : null}</div>
            </div>
            <div className="ds-grid-3">
              <div className="ds-field"><span className="ds-label">백엔드 URL (선택)</span><input className="ds-input" value={form.backendUrl} onChange={(event) => setForm({ ...form, backendUrl: event.target.value })} placeholder="공급자 기본값" /></div>
              <div className="ds-field"><span className="ds-label">출력 언어</span><select className="ds-select" value={form.language} onChange={(event) => setForm({ ...form, language: event.target.value })}>{meta.output_languages.map((language) => <option key={language} value={language}>{language === "__custom__" ? "직접 입력" : language}</option>)}</select>{form.language === "__custom__" ? <input className="ds-input" value={form.customLanguage} onChange={(event) => setForm({ ...form, customLanguage: event.target.value })} placeholder="출력 언어" /> : null}</div>
              {form.provider === "google" ? <div className="ds-field"><span className="ds-label">Gemini 사고 모드</span><select className="ds-select" value={form.googleThinkingLevel} onChange={(event) => setForm({ ...form, googleThinkingLevel: event.target.value })}><option value="high">사고 사용</option><option value="minimal">최소화</option></select></div> : null}
              {form.provider === "openai" ? <div className="ds-field"><span className="ds-label">OpenAI 추론 강도</span><select className="ds-select" value={form.openaiReasoningEffort} onChange={(event) => setForm({ ...form, openaiReasoningEffort: event.target.value })}><option value="low">낮음</option><option value="medium">보통</option><option value="high">높음</option></select></div> : null}
              {form.provider === "anthropic" ? <div className="ds-field"><span className="ds-label">Anthropic 추론 강도</span><select className="ds-select" value={form.anthropicEffort} onChange={(event) => setForm({ ...form, anthropicEffort: event.target.value })}><option value="low">낮음</option><option value="medium">보통</option><option value="high">높음</option></select></div> : null}
            </div>
            <div className="ds-row" style={{ flexWrap: "wrap" }}><label className="ds-row ds-data-sm"><input type="checkbox" checked={form.checkpointEnabled} onChange={(event) => setForm({ ...form, checkpointEnabled: event.target.checked })} /> 체크포인트 / 이어서 실행</label><label className="ds-row ds-data-sm"><input type="checkbox" checked={form.clearCheckpoints} onChange={(event) => setForm({ ...form, clearCheckpoints: event.target.checked })} /> 이번 실행 전 체크포인트 비우기</label></div>
            <div className="ds-row" style={{ flexWrap: "wrap" }}><button className="ds-btn ds-btn--primary" type="submit" disabled={source !== "live" || mutation.busy !== null || !operatorToken.trim()}>{mutation.busy === "create" ? "등록 중…" : "분석 시작"}</button><span className="ds-hint">운영자 인증과 확인 후 LLM 실행 대기열에 등록한다.</span></div>
          </form>
        )}
      </div>

      <div className="ds-card">
        <div className="ds-row" style={{ marginBottom: "var(--ds-space-sm)" }}><span className="ds-prose-title">보고서 조회</span>{lookup.status === "mock" ? <span className="ds-badge ds-badge--muted">샘플 결과</span> : lookup.status === "live" ? <span className="ds-badge ds-badge--up">실데이터</span> : null}</div>
        <form className="ds-row" style={{ flexWrap: "wrap" }} onSubmit={(event) => { event.preventDefault(); void runLookup(lookupTicker); }}><input className="ds-input" style={{ maxWidth: 260 }} value={lookupTicker} onChange={(event) => setLookup((previous) => ({ ...previous, ticker: event.target.value }))} placeholder="티커" /><button className="ds-btn ds-btn--secondary" type="submit" disabled={lookup.status === "loading"}>{lookup.status === "loading" ? <RefreshCw className="ds-icon ds-icon--sm" /> : <Search className="ds-icon ds-icon--sm" />} 조회</button><span className="ds-hint">최근 완료 런의 티커가 기본값이며 최신 3건까지 표시한다.</span></form>
        {lookup.status === "idle" ? null : lookup.items.length === 0 && lookup.status !== "loading" ? <div className="ds-empty" style={{ marginTop: "var(--ds-space-md)" }}>&ldquo;{lookup.queriedTicker}&rdquo; 저장 보고서가 없습니다.</div> : <div className="ds-grid-3" style={{ marginTop: "var(--ds-space-md)" }}>{lookup.items.map((item) => <div key={`${item.run_id}-${item.analysis_date}`} className="ds-card ds-card--sunken"><div className="ds-row"><strong>{item.ticker}</strong><span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{item.analysis_date}</span>{signalBadge(item.signal)}</div><p className="ds-prose-sm">{item.trade_plan?.executive_summary ?? item.thesis?.summary ?? item.research_plan?.recommendation ?? "요약 없음"}</p><div className="ds-row" style={{ flexWrap: "wrap" }}>{lookup.status === "live" && item.report_available ? <a className="ds-link ds-data-sm" href={tradingAgentsReportHtmlPath(item.run_id)} target="_blank" rel="noreferrer">HTML</a> : null}{lookup.status === "live" && item.report_docx_available ? <a className="ds-link ds-data-sm" href={tradingAgentsReportDocxPath(item.run_id)} target="_blank" rel="noreferrer">Word</a> : null}{lookup.status === "live" && item.structured_report_available ? <a className="ds-link ds-data-sm" href={tradingAgentsStructuredReportPath(item.run_id)} target="_blank" rel="noreferrer">구조화 JSON</a> : null}{lookup.status === "mock" ? <span className="ds-data-sm" style={{ color: "var(--ds-ink-faint)" }}>샘플 — 산출물 링크 없음</span> : null}</div></div>)}</div>}
      </div>
    </BoardShell>
  );
}
