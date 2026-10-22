"use client";

/**
 * TradingAgents 정식 실행 보드(화면 이름 「AI 분석」).
 *
 * 실행 옵션은 업스트림 `/api/meta`를 매 회차 목록과 함께 읽는다. 모델 ID와
 * 공급자 구성을 프론트에 복사하지 않으며, 모든 쓰기는 live 응답일 때만 연다.
 * mutation용 operator token은 이 컴포넌트 메모리에만 두고 저장소에는 쓰지 않는다.
 * 목록은 작은 요약 DTO로 폴링하고 선택한 한 건만 상세 조회한다. 목록마다 모든
 * 상세를 다시 가져오는 N+1 방식은 대형 보고서가 UI를 멈추게 하므로 기각했다.
 * 조회 실패는 「조회 실패」와 다시 시도로 보이며 샘플 자료로 채우지 않는다.
 */

import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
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
import { useLiveBoard } from "@/lib/boards/live-boards";
import { AGENT_TEAMS } from "./mocks";
import {
  AGENT_STATUS_META,
  RUN_STATUS_META,
  agentTickerCode,
  createFlightGate,
  statusCountText,
  alphaQuotaNotice,
  contextBundleText,
  defaultProvider,
  formatAgentTicker,
  formatRunTime,
  messageContentText,
  messageTypeLabel,
  modelOptionLabel,
  outputLanguageLabel,
  parseAgentTicker,
  providerLabel,
  providerUsable,
  requestErrorText,
  runErrorText,
  signalLabel,
  sourceStatusMeta,
  toneBadge,
  type StatusTone,
} from "./agents-display";
import { createNameLookups, lookupAgentTicker, type AgentTickerLookup } from "./ticker-names";
import { isUncertainFailure, newRequestId, pendingSubmits, resendConfirmText, settlesOnError, type PendingSubmit } from "./pending-submit";
import { PendingChoiceDialog, type PendingChoice } from "./PendingChoiceDialog";
import { OperatorAuthDialog } from "./OperatorAuthDialog";
import styles from "./agents.module.css";
import { formatNumber, formatKstTimestamp } from "@/generated/frontend-shared/utils/desk-format";

function ToneBadge({ tone, children, title }: { tone: StatusTone; children: ReactNode; title?: string }) {
  const badge = toneBadge(tone);
  return (
    <span className={badge.className} style={badge.color ? { color: badge.color } : undefined} title={title}>
      {badge.dot ? <span className={badge.dot} /> : null}
      {children}
    </span>
  );
}

function statusBadge(status: string, agents = false) {
  const table = agents ? AGENT_STATUS_META : RUN_STATUS_META;
  const meta = table[status] ?? { label: status, tone: "idle" as const };
  return <ToneBadge tone={meta.tone}>{meta.label}</ToneBadge>;
}

function signalBadge(signal?: string | null) {
  if (!signal) return <span style={{ color: "var(--ds-ink-faint)" }}>—</span>;
  const value = signal.toLowerCase();
  const tone = /over|buy|bull|long|매수/.test(value)
    ? "ds-badge--up"
    : /under|sell|bear|short|매도/.test(value)
      ? "ds-badge--down"
      : "ds-badge--muted";
  return <span className={`ds-badge ${tone}`}>{signalLabel(signal)}</span>;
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

type DataSource = "loading" | "live" | "failed";

interface AgentsBundle {
  runs: TradingAgentsRunSummary[];
  health: TradingAgentsHealthResponse | null;
  meta: TradingAgentsMetaResponse;
  alphaQuota: TradingAgentsAlphaQuotaResponse | null;
}

const NO_RUNS: TradingAgentsRunSummary[] = [];

interface LookupState {
  ticker: string | null;
  status: "idle" | "loading" | "live" | "failed";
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
  // 키가 설정된 공급자를 기본으로 둔다. 하나도 없으면 첫 항목을 보이되 실행은 잠근다.
  const provider = defaultProvider(meta.providers, meta.env_status) ?? meta.providers[0];
  if (!provider) return null;
  return {
    ticker: "",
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
const WATCH_TARGET_LABELS: Record<string, string> = { dry: "모의", live: "실전" };

export default function AgentsBoardPage() {
  const [theme, toggleTheme] = useDsTheme();
  const viewportMode = useViewportMode();
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [selectedDetail, setSelectedDetail] = useState<TradingAgentsRun | null>(null);
  const [detailError, setDetailError] = useState<string | null>(null);
  const [detailRetry, setDetailRetry] = useState(0);
  const [lookup, setLookup] = useState<LookupState>({
    ticker: null,
    status: "idle",
    items: [],
    queriedTicker: null,
  });
  const lookupSeq = useRef(0);
  // 결과를 모르는 워치봇 작업 요청 — 같은 입력으로 다시 누르면 같은 번호로 보내 중복 생성을 막는다.
  const uncertainWatchJob = useRef<{ id: string; key: string } | null>(null);
  const [form, setForm] = useState<FormState | null>(null);
  const [tickerCheck, setTickerCheck] = useState<{ input: string; result: AgentTickerLookup | "checking" } | null>(null);
  const [tickerNames, setTickerNames] = useState<Record<string, string | null>>({});
  const nameLookups = useRef(createNameLookups());
  const submitGate = useRef(createFlightGate());
  // 결과가 확정되지 않은 생성 요청(세션 저장소). 목록이 갱신될 때마다 다시 읽는다 — 이전 화면의 응답이 늦게 확정했을 수 있다.
  const [pendingList, setPendingList] = useState<PendingSubmit[]>([]);
  // 「알림 닫기」는 알림만 숨긴다 — 요청 기록(번호)은 결과가 확정될 때까지 남는다.
  const [hiddenPending, setHiddenPending] = useState<ReadonlySet<string>>(() => new Set());
  // 미확인 요청이 있을 때 새 분석 시작 전 선택(이전 요청 다시 보내기 / 새 분석 / 취소).
  const [pendingChoice, setPendingChoice] = useState<{ facts: string; count: number; resolve: (choice: PendingChoice) => void } | null>(null);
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

  const source: DataSource = board.data ? "live" : board.error ? "failed" : "loading";
  const runs = board.data ? board.data.runs : NO_RUNS;
  const health = board.data?.health ?? null;
  const meta = board.data?.meta ?? null;
  const alphaQuota = board.data?.alphaQuota ?? null;
  const { refresh: refreshBoard } = board;

  useEffect(() => {
    if (!form && meta) setForm(buildInitialForm(meta));
  }, [form, meta]);

  // 화면이 해제되면 아직 등록 전인 제출을 무효화한다(재진입한 새 화면과 잠금을 공유하지 않으므로).
  useEffect(() => {
    const gate = submitGate.current;
    return () => gate.close();
  }, []);

  // 목록·조회 결과의 종목 이름 — 받은 이름은 다시 묻지 않고, 조회 실패는 목록이 갱신될 때마다(자동·즉시 갱신) 다시 묻는다.
  const nameTickers = useMemo(
    () => [...new Set([...runs.map((run) => run.ticker), ...lookup.items.map((item) => item.ticker)])].sort().join("|"),
    [runs, lookup.items],
  );
  const syncedAtMs = board.syncedAt?.getTime() ?? 0;
  useEffect(() => {
    setPendingList(pendingSubmits.list());
  }, [syncedAtMs]);
  useEffect(() => {
    if (!nameTickers) return;
    nameLookups.current(nameTickers.split("|"), (ticker, name) =>
      setTickerNames((previous) => ({ ...previous, [ticker]: name })),
    );
  }, [nameTickers, syncedAtMs]);
  const tickerText = (ticker: string) => formatAgentTicker(ticker, tickerNames[ticker]);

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
  const providerReady = Boolean(formProvider && meta && providerUsable(formProvider, meta.env_status));
  const keyedProviders = meta ? meta.providers.filter((item) => item.env_var && meta.env_status[item.env_var] === true).length : 0;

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
          if (active) {
            setSelectedDetail(detail);
            setDetailError(null);
          }
        })
        .catch((error) => {
          if (active) setDetailError(requestErrorText(error));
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
  }, [effectiveSelectedId, selectedSummary?.status, source, detailRetry]);

  const statusCounts = useMemo(() => {
    if (!board.data) return null;
    const counts: Record<string, number> = {};
    for (const run of runs) counts[run.status] = (counts[run.status] ?? 0) + 1;
    return counts;
  }, [runs, board.data]);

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
    const ticker = completed[0]?.ticker ?? runs[0]?.ticker ?? "";
    return ticker ? agentTickerCode(ticker) : "";
  }, [runs]);
  const lookupTicker = lookup.ticker ?? defaultLookupTicker;

  const runLookup = useCallback(async (ticker: string) => {
    const query = ticker.trim();
    if (!query) return;
    const seq = ++lookupSeq.current;
    setLookup((previous) => ({ ...previous, status: "loading" }));
    try {
      const response = await lookupTradingAgentsReports({ ticker: query, limit: 3 });
      if (seq !== lookupSeq.current) return;
      setLookup((previous) => ({
        ...previous,
        status: "live",
        items: response.items,
        queriedTicker: query,
      }));
    } catch {
      if (seq !== lookupSeq.current) return;
      setLookup((previous) => ({ ...previous, status: "failed", items: [], queriedTicker: query }));
    }
  }, []);

  const checkTicker = useCallback(async (input: string) => {
    if (!input.trim()) {
      setTickerCheck(null);
      return null;
    }
    setTickerCheck({ input, result: "checking" });
    const result = await lookupAgentTicker(input);
    setTickerCheck((previous) => (previous?.input === input ? { input, result } : previous));
    return result;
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
          error: kind === "watch-job" && isUncertainFailure(error)
            ? "생성 여부 확인 중 — 워치봇 화면에서 확인"
            : requestErrorText(error),
        }));
      }
    },
    [refreshBoard],
  );

  const failForm = (error: string) => setMutation((previous) => ({ ...previous, message: null, error }));

  // 종목 확인을 기다리는 동안에도 「분석 시작」이 잠기도록 등록 전 과정 동안 busy 를 두고, 동기 깃발로 재진입을 막는다.
  const submitRun = () =>
    submitGate.current.run(async (current) => {
      setMutation((previous) => ({ ...previous, busy: "create", message: null, error: null }));
      try {
        await submitRunOnce(current);
      } finally {
        setMutation((previous) => (previous.busy === "create" ? { ...previous, busy: null } : previous));
      }
    });

  const submitRunOnce = async (current: () => boolean) => {
    if (!form || !meta || source !== "live") return;
    const token = operatorToken.trim();
    if (!token) {
      failForm("분석을 시작하려면 관리자 인증이 필요합니다.");
      return;
    }
    if (!formProvider || !providerReady) {
      failForm("선택한 AI 서비스는 키가 설정되지 않아 실행할 수 없습니다.");
      return;
    }
    const quickModel = form.quickModel === "custom" ? form.customQuickModel.trim() : form.quickModel;
    const deepModel = form.deepModel === "custom" ? form.customDeepModel.trim() : form.deepModel;
    const outputLanguage = form.language === "__custom__" ? form.customLanguage.trim() : form.language;
    const parsed = parseAgentTicker(form.ticker);
    if (!parsed || !form.analysisDate || !form.analysts.length) {
      failForm("종목·분석일·분석가(1명 이상)를 입력하세요.");
      return;
    }
    if (!quickModel || !deepModel || !outputLanguage) {
      failForm("모델과 출력 언어를 입력하세요.");
      return;
    }
    // 국장 종목은 마스터의 시장으로 접미사(.KS/.KQ)를 붙인다. 확인하지 못한 코드는 보내지 않는다.
    let ticker = parsed.kind === "kr" ? (parsed.suffix ? `${parsed.code}.${parsed.suffix}` : parsed.code) : parsed.symbol;
    let display = parsed.kind === "kr" ? parsed.code : parsed.symbol;
    const check = await checkTicker(form.ticker);
    // 확인을 기다리는 사이 화면을 떠났으면(해제) 확인 창·등록으로 넘어가지 않는다.
    if (!current()) return;
    if (check?.status === "found") {
      ticker = check.ticker;
      display = `${check.name} (${display})`;
    } else if (parsed.kind === "kr" && !(check?.status === "failed" && parsed.suffix)) {
      failForm(check?.status === "not_found" ? "국내 종목코드를 찾지 못했습니다. 코드를 확인하세요." : "종목을 확인하지 못했습니다. 잠시 후 다시 시도하세요.");
      return;
    }
    const payload: TradingAgentsCreateRunRequest = {
      ticker,
      analysis_date: form.analysisDate,
      analysts: form.analysts,
      research_depth: form.depth,
      llm_provider: form.provider,
      // 비운 주소는 서버 기본값(runtime_config.default_backend_url = meta backend_url)과 같다 — 같은 분석으로 묶는다.
      backend_url: form.backendUrl.trim() || formProvider.backend_url || null,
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
    // 접수 여부 미확인 요청이 하나라도 있으면(입력이 같든 다르든) 새로 보내기 전에 선택을 받는다.
    const unsettled = pendingSubmits.defaultFor(payload);
    if (!unsettled) {
      if (!window.confirm(`${display} 분석을 ${providerLabel(formProvider)} 모델로 대기열에 등록할까요? AI 사용량(요금)이 발생합니다.`)) return;
      await sendCreate(pendingSubmits.newPending(payload, display), token);
      return;
    }
    const choice = await new Promise<PendingChoice>((resolve) =>
      setPendingChoice({ facts: resendConfirmText(unsettled, Date.now()), count: pendingSubmits.list().length, resolve }),
    );
    if (!current() || choice === "cancel") return;
    await sendCreate(choice === "resend" ? unsettled : pendingSubmits.newPending(payload, display), token);
  };

  /**
   * 생성 요청 전송. 기록은 성공 응답 또는 최초 전송의 검증 거절(400/422)에서만 지운다.
   * 그 밖의 거절·망 오류는 미확인 기록으로 남아, 다음 시작 때 확인을 받는다.
   */
  const sendCreate = async (pending: PendingSubmit, token: string) => {
    const attempt = pendingSubmits.markAttempt(pending);
    const payload: TradingAgentsCreateRunRequest = { ...pending.payload, client_request_id: pending.id };
    setPendingList(pendingSubmits.list());
    try {
      const response = await createTradingAgentsRun(payload, token);
      pendingSubmits.resolve(pending.id);
      setSelectedId(response.run_id);
      setMutation((previous) => ({ ...previous, message: `${pending.display} 분석을 대기열에 등록했습니다.`, error: null }));
      await refreshBoard();
    } catch (error) {
      if (settlesOnError(error, attempt)) {
        pendingSubmits.resolve(pending.id);
        setMutation((previous) => ({ ...previous, message: null, error: requestErrorText(error) }));
      } else {
        setMutation((previous) => ({
          ...previous,
          message: null,
          error: isUncertainFailure(error)
            ? `${pending.display} 분석 요청의 접수 여부 확인 중 — 실행 내역에서 확인하세요.`
            : `${requestErrorText(error)} 이 요청은 접수 여부 미확인으로 남습니다.`,
        }));
        await refreshBoard();
      }
    } finally {
      setPendingList(pendingSubmits.list());
    }
  };

  const resendPending = (pending: PendingSubmit) =>
    submitGate.current.run(async (current) => {
      const token = operatorToken.trim();
      if (!token) {
        failForm("다시 보내려면 관리자 인증이 필요합니다.");
        return;
      }
      if (!current() || !window.confirm(`${resendConfirmText(pending, Date.now())} 같은 번호로 다시 보낼까요?`)) return;
      setMutation((previous) => ({ ...previous, busy: "create", message: null, error: null }));
      try {
        await sendCreate(pending, token);
      } finally {
        setMutation((previous) => (previous.busy === "create" ? { ...previous, busy: null } : previous));
      }
    });

  const dismissPending = (pending: PendingSubmit) => {
    setHiddenPending((previous) => new Set(previous).add(pending.id));
  };
  const visiblePending = pendingList.filter((pending) => !hiddenPending.has(pending.id));

  const cancelSelected = async () => {
    if (!selected || source !== "live") return;
    const name = tickerText(selected.ticker);
    if (!window.confirm(`${name} 분석을 강제 중지할까요?`)) return;
    await mutate(
      "cancel",
      async () => {
        await cancelTradingAgentsRun(selected.run_id, operatorToken.trim());
        return `${name} 분석 중지 요청을 반영했습니다.`;
      },
      selected.run_id,
    );
  };

  const requeueSelected = async () => {
    if (!selected || source !== "live") return;
    const name = tickerText(selected.ticker);
    if (!window.confirm(`${name} 분석을 처음부터 다시 대기열에 넣을까요?`)) return;
    await mutate(
      "requeue",
      async () => {
        await requeueTradingAgentsRun(selected.run_id, operatorToken.trim());
        return `${name} 분석을 다시 대기열에 넣었습니다.`;
      },
      selected.run_id,
    );
  };

  const createWatchJob = async () => {
    if (!selected || source !== "live") return;
    const quantity = Math.floor(mutation.watch.quantity);
    if (!Number.isFinite(quantity) || quantity < 1) {
      failForm("회당 수량은 1 이상의 정수여야 합니다.");
      return;
    }
    const targets: Array<"dry" | "live"> = [];
    if (mutation.watch.dry) targets.push("dry");
    if (mutation.watch.live) targets.push("live");
    if (!targets.length) {
      failForm("워치봇 대상(모의·실전)을 하나 이상 선택하세요.");
      return;
    }
    const warning = mutation.watch.live
      ? "실전 워치봇에도 꺼진 상태의 작업을 만듭니다. 만든 뒤 워치봇 실전 화면에서 따로 확인하기 전에는 시작되지 않습니다. 계속할까요?"
      : "모의 워치봇에 작업을 만들고 바로 시작합니다. 계속할까요?";
    if (!window.confirm(warning)) return;
    await mutate(
      "watch-job",
      async () => {
        const request = { targets, execution_provider: mutation.watch.executionProvider, quantity_per_trade: quantity };
        const key = JSON.stringify([selected.run_id, request]);
        const pending = uncertainWatchJob.current?.key === key ? uncertainWatchJob.current : { id: newRequestId(), key };
        uncertainWatchJob.current = pending;
        let response;
        try {
          response = await createTradingAgentsWatchJob(selected.run_id, { ...request, client_request_id: pending.id }, operatorToken.trim());
        } catch (error) {
          if (!isUncertainFailure(error)) uncertainWatchJob.current = null;
          throw error;
        }
        uncertainWatchJob.current = null;
        const summary = response.results
          .map((result) => `${WATCH_TARGET_LABELS[result.target] ?? result.target}: ${result.ok ? "성공" : "실패"}`)
          .join(" · ");
        return `워치봇 작업 만들기 결과 — ${summary}`;
      },
      selected.run_id,
    );
  };

  const syncedText = board.syncedAt ? formatKstTimestamp(board.syncedAt.toISOString(), { seconds: true }) : "—";
  const statusChip =
    source === "live" ? (
      board.error ? <ToneBadge tone="fail">갱신 실패 · 마지막 갱신 {syncedText}</ToneBadge> : <ToneBadge tone="ok">갱신 {syncedText}</ToneBadge>
    ) : source === "failed" ? (
      <ToneBadge tone="fail">조회 실패</ToneBadge>
    ) : (
      <span className="ds-badge ds-badge--muted">불러오는 중…</span>
    );

  const healthOk = board.ok && health?.status === "ok";
  // 목록은 받았는데 잔여 조회만 실패하면 「확인 중」으로 두지 않는다.
  const alphaText = alphaQuotaNotice(alphaQuota, Boolean(board.data || board.error));
  // 상세를 아직 못 받았거나 실패하면 수집 상태를 「없음」으로 보이지 않는다.
  const detailLoaded = Boolean(selected && selectedDetail?.run_id === selected.run_id);
  const canCancel = selected?.status === "queued" || selected?.status === "running";
  const canRequeue = selected?.status === "failed" || selected?.status === "cancelled";
  const selectedActive = selected?.status === "queued" || selected?.status === "running";
  const hasStructuredReport = Boolean(selected?.structured_report_file || selected?.structured_report_url);
  const groupedReports = Object.entries(selected?.report_sections ?? {}).filter(([, report]) => report.markdown);
  const individualReports = Object.entries(selected?.individual_report_sections ?? {}).filter(([, report]) => report.markdown);
  const recentMessages = (selected?.messages ?? selected?.messages_tail ?? []).slice(-20);
  const sourceLabels = new Map((meta?.source_catalog ?? []).map((item) => [item.key, item.label]));
  const sourceStatuses = Object.entries(selected?.context_bundle_source_status ?? {}).sort(([left], [right]) => left.localeCompare(right));
  const currentSection = selected?.current_report_section
    ? selected.report_sections?.[selected.current_report_section]?.title ?? null
    : null;
  const secRecovery = selected?.context_bundle_recovery?.sec;
  const selectedProvider = meta?.providers.find((item) => item.provider === selected?.request?.llm_provider) ?? null;
  const runsEmpty =
    source === "loading" ? "실행 내역을 불러오는 중…" : source === "failed" ? "실행 내역을 불러오지 못했습니다." : "실행 내역이 없습니다.";
  const tickerHint = (() => {
    if (!form || !tickerCheck || tickerCheck.input !== form.ticker) return null;
    const result = tickerCheck.result;
    if (result === "checking") return { text: "종목 확인 중…", danger: false };
    if (result.status === "found") {
      return { text: [result.name, agentTickerCode(form.ticker), result.market].filter(Boolean).join(" · "), danger: false };
    }
    if (result.status === "failed") return { text: "종목 확인 실패 — 분석 시작 때 다시 확인합니다.", danger: true };
    return parseAgentTicker(form.ticker)?.kind === "kr"
      ? { text: "국내 종목코드를 찾지 못했습니다.", danger: true }
      : { text: "종목 이름을 찾지 못했습니다. 입력한 기호 그대로 분석합니다.", danger: false };
  })();

  return (
    <BoardShell
      title="AI 분석"
      subtitle="여러 AI 분석가가 종목을 분석해 보고서를 작성합니다"
      active="/markets/agents"
      theme={theme}
      onToggleTheme={toggleTheme}
      status={statusChip}
    >
      <div className="ds-card" data-testid="tradingagents-execution-header">
        <div className="ds-row" style={{ flexWrap: "wrap", gap: "var(--ds-space-sm)" }}>
          <span className="ds-prose-title">AI 분석 현황</span>
          {source === "loading" ? (
            <ToneBadge tone="idle">분석 서버 확인 중</ToneBadge>
          ) : (
            <ToneBadge tone={healthOk ? "ok" : "fail"}>{healthOk ? "분석 서버 연결됨" : "분석 서버 응답 없음"}</ToneBadge>
          )}
          <span className="ds-data-md" style={{ color: "var(--ds-ink-muted)" }}>
            대기 {statusCountText(statusCounts, "queued")} · 실행 중 {statusCountText(statusCounts, "running")} · 완료{" "}
            {statusCountText(statusCounts, "completed")} · 실패 {statusCountText(statusCounts, "failed")} · 취소{" "}
            {statusCountText(statusCounts, "cancelled")}
          </span>
          <div className="ds-topbar-spacer" />
          <span
            className={toneBadge(alphaQuota?.rate_limit_detected_at ? "fail" : "idle").className}
            style={alphaQuota?.rate_limit_detected_at ? { color: "var(--ds-danger)" } : undefined}
            data-testid="alpha-vantage-quota"
            title={ALPHA_QUOTA_TOOLTIP}
            aria-label={`${alphaText}. ${ALPHA_QUOTA_TOOLTIP}`}
          >
            {alphaText}
          </span>
          <button className="ds-btn ds-btn--utility" type="button" onClick={() => setAuthDialogOpen(true)}>
            {operatorToken.trim() ? "관리자 인증됨" : "관리자 인증"}
          </button>
          <button className="ds-btn ds-btn--utility" type="button" onClick={() => void refreshBoard()}>
            <RefreshCw className="ds-icon ds-icon--sm" /> 즉시 갱신
          </button>
        </div>
        <div className="ds-row" style={{ flexWrap: "wrap", gap: 5, marginTop: 7 }} aria-label="분석 자료 출처">
          {(meta?.source_catalog ?? []).map((item) => <span key={item.key} className="ds-badge ds-badge--muted" title={`빠지면 영향: ${item.impact}`}>{item.label}</span>)}
        </div>
        <PendingChoiceDialog
          facts={pendingChoice?.facts ?? null}
          count={pendingChoice?.count ?? 0}
          className={styles.authDialog}
          onChoose={(choice) => {
            pendingChoice?.resolve(choice);
            setPendingChoice(null);
          }}
        />
        <OperatorAuthDialog open={authDialogOpen} token={operatorToken} onTokenChange={setOperatorToken} onClose={() => setAuthDialogOpen(false)} className={styles.authDialog} />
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
              <span className={`ds-data-lg ${styles.nowrap}`} style={{ fontWeight: 600 }}>실행 내역</span>
              <span className={`ds-badge ds-badge--muted ${styles.nowrap}`}>15초마다 갱신</span>
            </div>
            {source === "failed" ? (
              <button className="ds-btn ds-btn--sm ds-btn--utility" type="button" onClick={() => void refreshBoard()}>다시 시도</button>
            ) : null}
          </div>
          {viewportMode === "mobile" ? (
            <div className={`ds-mobile-data-list ${styles.runCards}`} data-testid="agents-runs-mobile-cards">
              {runs.length === 0 ? (
                <div className="ds-empty" style={{ margin: "var(--ds-space-md)" }}>{runsEmpty}</div>
              ) : runs.map((run) => (
                <MobileDataCard
                  key={run.run_id}
                  title={tickerNames[run.ticker] ?? agentTickerCode(run.ticker)}
                  subtitle={tickerNames[run.ticker] ? agentTickerCode(run.ticker) : undefined}
                  highlights={[
                    { label: "상태", value: statusBadge(run.status) },
                    { label: "분석일", value: run.analysis_date ?? "—" },
                  ]}
                  details={[
                    { label: "요청 시각", value: formatRunTime(run.created_at) },
                    { label: "완료 시각", value: run.status === "queued" && run.queue_position != null ? `대기 ${run.queue_position}번` : formatRunTime(run.completed_at) },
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
              <thead><tr><th>상태</th><th>종목</th><th>분석일</th><th>요청 시각</th><th>완료 시각</th></tr></thead>
              <tbody>
                {runs.length === 0 ? (
                  <tr><td colSpan={5}><div className="ds-empty" style={{ margin: "var(--ds-space-md)" }}>{runsEmpty}</div></td></tr>
                ) : runs.map((run) => (
                  <tr
                    key={run.run_id}
                    onClick={() => {
                      setSelectedId(run.run_id);
                    }}
                    title="누르면 아래에 상세가 열립니다"
                    style={{ cursor: "pointer", background: selected?.run_id === run.run_id ? "var(--ds-surface-sunken)" : undefined }}
                  >
                    <td>{statusBadge(run.status)}</td>
                    <td><strong>{tickerText(run.ticker)}</strong></td>
                    <td>{run.analysis_date ?? "—"}</td>
                    <td className="ds-data-sm">{formatRunTime(run.created_at)}</td>
                    <td className="ds-data-sm">{run.status === "queued" && run.queue_position != null ? `대기 ${run.queue_position}번` : formatRunTime(run.completed_at)}</td>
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
              <span className="ds-prose-title">분석 단계</span>
              <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{tickerText(selected.ticker)}</span>
              <details className="ds-data-sm"><summary>실행 정보</summary><span>실행 번호: {selected.run_id}</span></details>
              {statusBadge(selected.status)}
              <div className="ds-topbar-spacer" />
              {canCancel ? <button className="ds-btn ds-btn--sm ds-btn--danger" type="button" disabled={source !== "live" || mutation.busy !== null || !operatorToken.trim()} onClick={() => void cancelSelected()}>강제 중지</button> : null}
              {canRequeue ? <button className="ds-btn ds-btn--sm ds-btn--secondary" type="button" disabled={source !== "live" || mutation.busy !== null || !operatorToken.trim()} onClick={() => void requeueSelected()}>재시작</button> : null}
            </div>
            {agentGroups.length ? (
              <div><table className="ds-table"><thead><tr><th>팀</th><th>담당</th><th className="ds-t-right">상태</th></tr></thead><tbody>{agentGroups.flatMap((group) => group.agents.map((agent, index) => <tr key={`${group.team}-${agent.name}`}><td className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{index === 0 ? group.team : ""}</td><td>{agent.name}</td><td className="ds-t-right">{statusBadge(agent.status, true)}</td></tr>))}</tbody></table></div>
            ) : <div className="ds-empty">분석 단계 정보가 없습니다.</div>}
            {selectedActive && currentSection ? <p className="ds-hint">작성 중: {currentSection}</p> : null}
            {selected.error ? <p className="ds-hint" style={{ color: "var(--ds-danger)" }}>{runErrorText(selected.error)}</p> : null}
            {detailError ? (
              <p className="ds-hint" role="alert" style={{ color: "var(--ds-danger)" }}>
                상세 조회 실패 — {detailError}{" "}
                <button className="ds-btn ds-btn--sm ds-btn--utility" type="button" onClick={() => setDetailRetry((value) => value + 1)}>다시 조회</button>
              </p>
            ) : null}
          </div>

          <div className="ds-card">
            <span className="ds-prose-title">실행 기록 · 보고서 파일</span>
            <div style={{ marginTop: "var(--ds-space-sm)" }}><table className="ds-table"><tbody>
              <tr><td>AI 호출</td><td className="ds-t-right">{fmtInt(selected.stats?.llm_calls)}</td></tr>
              <tr><td>자료 조회 호출</td><td className="ds-t-right">{fmtInt(selected.stats?.tool_calls)}</td></tr>
              <tr><td>AI 입력 / 출력량(토큰)</td><td className="ds-t-right">{fmtInt(selected.stats?.tokens_in)} / {fmtInt(selected.stats?.tokens_out)}</td></tr>
              <tr><td>소요 시간</td><td className="ds-t-right">{fmtDuration(selected.started_at, selected.completed_at) ?? "—"}</td></tr>
              <tr><td>사용 모델</td><td className="ds-t-right ds-data-sm" style={{ whiteSpace: "normal", overflowWrap: "anywhere" }}>{selectedProvider ? providerLabel(selectedProvider) : selected.request?.llm_provider ?? "—"} · {selected.request?.quick_model ?? "—"} / {selected.request?.deep_model ?? "—"}</td></tr>
              <tr><td>분석 자료 수집</td><td className="ds-t-right ds-data-sm" style={{ whiteSpace: "normal" }} title={selected.context_bundle_summary ?? undefined}>{detailLoaded ? contextBundleText(selected.context_bundle_status, selected.context_bundle_source_status) : "—"}</td></tr>
              {secRecovery ? <tr><td>SEC 공식 재무</td><td className="ds-t-right ds-data-sm">{secRecovery.recovery_required ? `복구 대기 · 다음 확인 ${formatRunTime(secRecovery.next_eligible_at)}` : secRecovery.status === "available" ? "수집 가능" : secRecovery.status === "unavailable" ? "수집 불가" : "확인 필요"}</td></tr> : null}
            </tbody></table></div>
            <div className="ds-row" style={{ flexWrap: "wrap", marginTop: "var(--ds-space-sm)" }}>
              {[
                ["보고서 텍스트", tradingAgentsReportMarkdownPath(selected.run_id), Boolean(selected.report_file)],
                ["보고서 Word", tradingAgentsReportDocxPath(selected.run_id), Boolean(selected.report_docx_file)],
                ["분석 자료(JSON)", tradingAgentsStructuredReportPath(selected.run_id), hasStructuredReport],
                ["보고서 보기", tradingAgentsReportHtmlPath(selected.run_id), Boolean(selected.report_file)],
              ].map(([label, href, available]) => source === "live" && available ? <a key={String(label)} className="ds-btn ds-btn--sm ds-btn--utility" href={String(href)} target="_blank" rel="noreferrer">{label}</a> : <span key={String(label)} className="ds-btn ds-btn--sm ds-btn--utility" style={{ opacity: 0.45, pointerEvents: "none" }}>{label}</span>)}
            </div>
            {selected.current_report_markdown ? <details style={{ marginTop: "var(--ds-space-md)" }}><summary className="ds-link ds-data-sm" style={{ cursor: "pointer" }}>{selectedActive ? "작성 중인 보고서 미리보기" : "보고서 미리보기"}</summary><pre className="ds-data-sm" style={{ whiteSpace: "pre-wrap", maxHeight: 280, overflow: "auto" }}>{selected.current_report_markdown.slice(0, 5000)}</pre></details> : null}
            <div style={{ marginTop: "var(--ds-space-sm)" }} aria-label="분석 자료 수집 상태">
              <strong className="ds-data-sm">자료 수집 상태{selectedActive ? ` · ${ACTIVE_DETAIL_POLL_MS / 1000}초마다 갱신` : ""}</strong>
              <div className="ds-row" style={{ flexWrap: "wrap", gap: 5, marginTop: 6 }}>
                {sourceStatuses.length ? sourceStatuses.map(([name, sourceStatus]) => {
                  const status = sourceStatusMeta(sourceStatus);
                  return <ToneBadge key={name} tone={status.tone}>{sourceLabels.get(name) ?? name} · {status.label}</ToneBadge>;
                }) : <span className="ds-data-sm" style={{ color: "var(--ds-ink-faint)" }}>{!detailLoaded ? (detailError ? "조회 실패" : "불러오는 중…") : selectedActive ? "수집을 기다리는 중입니다." : "수집 기록 없음"}</span>}
              </div>
              {recentMessages.length ? (
                <details style={{ marginTop: "var(--ds-space-xs)" }}>
                  <summary className="ds-link ds-data-sm" style={{ cursor: "pointer" }}>상세 실행 기록 ({recentMessages.length}건)</summary>
                  <div className="ds-stack" style={{ marginTop: "var(--ds-space-xs)", maxHeight: 300, overflowY: "auto" }}>{recentMessages.map((message, index) => <div className="ds-card ds-card--sunken ds-data-sm" key={`${message.timestamp ?? "message"}-${index}`}><strong style={{ color: message.type === "오류" ? "var(--ds-danger)" : undefined }}>{messageTypeLabel(message.type)}</strong> · {formatRunTime(message.timestamp)}<div style={{ whiteSpace: "pre-wrap" }}>{messageContentText(message)}</div></div>)}</div>
                </details>
              ) : null}
            </div>
          </div>
        </div>
      ) : null}

      {selected && hasStructuredReport ? (
        <div className="ds-card" data-testid="tradingagents-watch-job-panel">
          <div className="ds-row" style={{ flexWrap: "wrap", marginBottom: "var(--ds-space-sm)" }}>
            <Bot className="ds-icon ds-icon--md" />
            <span className="ds-prose-title">보고서로 워치봇 작업 만들기</span>
            <span className="ds-badge ds-badge--muted">매수 계획이 있는 보고서만 가능</span>
          </div>
          <div className="ds-grid-3">
            <div className="ds-field"><span className="ds-label">대상</span><label className="ds-row ds-data-sm"><input type="checkbox" checked={mutation.watch.dry} onChange={(event) => setMutation((previous) => ({ ...previous, watch: { ...previous.watch, dry: event.target.checked } }))} /> 워치봇 모의 · 만든 뒤 바로 시작</label><label className="ds-row ds-data-sm"><input type="checkbox" checked={mutation.watch.live} onChange={(event) => setMutation((previous) => ({ ...previous, watch: { ...previous.watch, live: event.target.checked } }))} /> 워치봇 실전 · 꺼진 상태로 생성</label></div>
            <div className="ds-field"><span className="ds-label">주문 증권사</span><select className="ds-select" value={mutation.watch.executionProvider} onChange={(event) => setMutation((previous) => ({ ...previous, watch: { ...previous.watch, executionProvider: event.target.value as TradingAgentsWatchJobRequest["execution_provider"] } }))}><option value="kis">한국투자증권</option><option value="kiwoom">키움증권</option><option value="ls">LS증권</option><option value="toss">토스증권</option></select></div>
            <div className="ds-field"><span className="ds-label">회당 수량</span><input className="ds-input" type="number" min={1} step={1} value={mutation.watch.quantity} onChange={(event) => setMutation((previous) => ({ ...previous, watch: { ...previous.watch, quantity: Number(event.target.value) } }))} /></div>
          </div>
          {mutation.watch.live ? <p className="ds-hint" style={{ color: "var(--ds-danger)" }}>실전 작업은 꺼진 상태로만 만들어집니다. 워치봇 실전 화면에서 따로 확인한 뒤 시작해야 합니다.</p> : null}
          <button className="ds-btn ds-btn--secondary" type="button" disabled={source !== "live" || mutation.busy !== null || !operatorToken.trim()} onClick={() => void createWatchJob()}>{mutation.busy === "watch-job" ? "만드는 중…" : "워치봇 작업 만들기"}</button>
        </div>
      ) : null}

      {selected && (groupedReports.length || individualReports.length) ? (
        <div className="ds-card">
          <span className="ds-prose-title">부분별 보고서(Word)</span>
          <div className="ds-grid-2" style={{ marginTop: "var(--ds-space-sm)" }}>
            <div><p className="ds-label">종합</p><div className="ds-stack">{groupedReports.map(([key, report]) => <div className="ds-card ds-card--sunken" key={key}><div className="ds-row"><strong>{report.title}</strong><div className="ds-topbar-spacer" />{source === "live" && report.docx_file ? <a className="ds-link ds-data-sm" href={tradingAgentsSectionReportDocxPath(selected.run_id, key)} target="_blank" rel="noreferrer">Word</a> : null}</div><p className="ds-prose-sm" style={{ whiteSpace: "pre-wrap" }}>{report.markdown.slice(0, 240)}{report.markdown.length > 240 ? "…" : ""}</p></div>)}</div></div>
            <div><p className="ds-label">담당별</p><div className="ds-stack">{individualReports.map(([key, report]) => <div className="ds-card ds-card--sunken" key={key}><div className="ds-row"><strong>{report.title}</strong><div className="ds-topbar-spacer" />{source === "live" && report.docx_file ? <a className="ds-link ds-data-sm" href={tradingAgentsAgentReportDocxPath(selected.run_id, key)} target="_blank" rel="noreferrer">Word</a> : null}</div><p className="ds-prose-sm" style={{ whiteSpace: "pre-wrap" }}>{report.markdown.slice(0, 240)}{report.markdown.length > 240 ? "…" : ""}</p></div>)}</div></div>
          </div>
        </div>
      ) : null}

      <div className="ds-card" data-testid="tradingagents-run-form">
        <div className="ds-row" style={{ flexWrap: "wrap", marginBottom: "var(--ds-space-sm)" }}>
          <span className="ds-prose-title">새 분석 실행</span>
          {meta ? <span className="ds-badge ds-badge--muted">키 설정된 AI 서비스 {keyedProviders}개</span> : <span className="ds-badge ds-badge--muted">{source === "failed" ? "분석 옵션 조회 실패" : "분석 옵션 불러오는 중"}</span>}
        </div>
        {!form || !meta || !formProvider ? <div className="ds-empty">{source === "loading" ? "분석 옵션을 불러오는 중입니다." : source === "failed" ? "분석 옵션을 불러오지 못해 실행을 잠갔습니다. 잠시 뒤 자동으로 다시 조회합니다." : "선택할 수 있는 AI 서비스가 없습니다."}</div> : (
          <form className="ds-stack" onSubmit={(event) => { event.preventDefault(); void submitRun(); }}>
            {keyedProviders === 0 ? <p className="ds-hint" role="alert" style={{ color: "var(--ds-danger)", margin: 0 }}>키가 설정된 AI 서비스가 없습니다. 관리자에게 AI 서비스 키 설정을 요청하세요.</p> : null}
            <div className="ds-grid-3">
              <div className="ds-field"><span className="ds-label">종목</span><input className="ds-input" value={form.ticker} onChange={(event) => setForm({ ...form, ticker: event.target.value })} onBlur={() => void checkTicker(form.ticker)} placeholder="종목코드 또는 미국 종목 기호 (예: 005930, AAPL)" required /><span className="ds-data-sm" aria-live="polite" style={{ minHeight: "1.5em", color: tickerHint?.danger ? "var(--ds-danger)" : "var(--ds-ink-muted)" }}>{tickerHint?.text ?? ""}</span></div>
              <div className="ds-field"><span className="ds-label">분석일</span><input className="ds-input" type="date" max={meta.defaults.analysis_date} value={form.analysisDate} onChange={(event) => setForm({ ...form, analysisDate: event.target.value })} required /></div>
              <div className="ds-field"><span className="ds-label">시장</span><select className="ds-select" value={form.marketProfile} onChange={(event) => setForm({ ...form, marketProfile: event.target.value })}>{meta.market_profiles.map((item) => <option key={item.value} value={item.value}>{item.label}</option>)}</select></div>
            </div>
            <div className="ds-field"><span className="ds-label">분석가</span><div className="ds-row" style={{ flexWrap: "wrap" }}>{meta.analysts.map((analyst) => { const active = form.analysts.includes(analyst.value); return <button key={analyst.value} type="button" onClick={() => toggleAnalyst(analyst.value)} className={`ds-btn ds-btn--sm ${active ? "ds-btn--primary" : "ds-btn--utility"}`}>{analyst.label}</button>; })}</div></div>
            <div className="ds-field"><span className="ds-label">분석 깊이</span><div className="ds-grid-3">{meta.research_depth_options.map((depth) => { const active = form.depth === depth.value; return <button key={depth.value} type="button" onClick={() => setForm({ ...form, depth: depth.value })} className={`ds-card ${active ? "ds-card--raised" : "ds-card--sunken"}`} style={{ textAlign: "left", cursor: "pointer", borderColor: active ? "var(--ds-primary)" : undefined, padding: "var(--ds-space-sm) var(--ds-space-md)" }}><div className="ds-data-lg" style={{ fontWeight: 600 }}>{depth.label}</div><div className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{depth.description}</div></button>; })}</div></div>
            <div className="ds-grid-3">
              <div className="ds-field"><span className="ds-label">AI 서비스</span><select className="ds-select" value={form.provider} onChange={(event) => setProvider(event.target.value)}>{meta.providers.map((provider) => <option key={provider.provider} value={provider.provider}>{providerLabel(provider)}{providerUsable(provider, meta.env_status) ? "" : " · 키 미설정"}</option>)}</select>{!providerReady ? <span className="ds-data-sm" style={{ color: "var(--ds-danger)" }}>키가 설정되지 않아 실행할 수 없습니다.</span> : null}</div>
              <div className="ds-field"><span className="ds-label">빠른 모델</span><select className="ds-select" value={form.quickModel} onChange={(event) => setForm({ ...form, quickModel: event.target.value })}>{formProvider.models.quick.map((model) => <option key={model.value} value={model.value}>{modelOptionLabel(model)}</option>)}</select>{form.quickModel === "custom" ? <input className="ds-input" value={form.customQuickModel} onChange={(event) => setForm({ ...form, customQuickModel: event.target.value })} placeholder="모델 이름 직접 입력" /> : null}</div>
              <div className="ds-field"><span className="ds-label">깊은 모델</span><select className="ds-select" value={form.deepModel} onChange={(event) => setForm({ ...form, deepModel: event.target.value })}>{formProvider.models.deep.map((model) => <option key={model.value} value={model.value}>{modelOptionLabel(model)}</option>)}</select>{form.deepModel === "custom" ? <input className="ds-input" value={form.customDeepModel} onChange={(event) => setForm({ ...form, customDeepModel: event.target.value })} placeholder="모델 이름 직접 입력" /> : null}</div>
            </div>
            <div className="ds-grid-3">
              <div className="ds-field"><span className="ds-label">접속 주소 (선택)</span><input className="ds-input" value={form.backendUrl} onChange={(event) => setForm({ ...form, backendUrl: event.target.value })} placeholder="비우면 AI 서비스 기본 주소" /></div>
              <div className="ds-field"><span className="ds-label">보고서 언어</span><select className="ds-select" value={form.language} onChange={(event) => setForm({ ...form, language: event.target.value })}>{meta.output_languages.map((language) => <option key={language} value={language}>{outputLanguageLabel(language)}</option>)}</select>{form.language === "__custom__" ? <input className="ds-input" value={form.customLanguage} onChange={(event) => setForm({ ...form, customLanguage: event.target.value })} placeholder="보고서 언어" /> : null}</div>
              {form.provider === "google" ? <div className="ds-field"><span className="ds-label">Gemini 사고 모드</span><select className="ds-select" value={form.googleThinkingLevel} onChange={(event) => setForm({ ...form, googleThinkingLevel: event.target.value })}><option value="high">사고 사용</option><option value="minimal">최소화</option></select></div> : null}
              {form.provider === "openai" ? <div className="ds-field"><span className="ds-label">OpenAI 추론 강도</span><select className="ds-select" value={form.openaiReasoningEffort} onChange={(event) => setForm({ ...form, openaiReasoningEffort: event.target.value })}><option value="low">낮음</option><option value="medium">보통</option><option value="high">높음</option></select></div> : null}
              {form.provider === "anthropic" ? <div className="ds-field"><span className="ds-label">Anthropic 추론 강도</span><select className="ds-select" value={form.anthropicEffort} onChange={(event) => setForm({ ...form, anthropicEffort: event.target.value })}><option value="low">낮음</option><option value="medium">보통</option><option value="high">높음</option></select></div> : null}
            </div>
            <div className="ds-row" style={{ flexWrap: "wrap" }}><label className="ds-row ds-data-sm"><input type="checkbox" checked={form.checkpointEnabled} onChange={(event) => setForm({ ...form, checkpointEnabled: event.target.checked })} /> 중단된 분석 이어서 실행</label><label className="ds-row ds-data-sm"><input type="checkbox" checked={form.clearCheckpoints} onChange={(event) => setForm({ ...form, clearCheckpoints: event.target.checked })} /> 이전 진행 기록을 지우고 처음부터</label></div>
            {mutation.busy !== "create" ? visiblePending.map((pending) => (
              <div key={pending.id} className="ds-row" role="status" style={{ flexWrap: "wrap", color: "var(--ds-warning)" }} data-testid="agents-pending-submit">
                <span className="ds-data-sm">접수 확인되지 않은 요청: {pending.display} — 실행 내역에서 확인하세요. 같은 입력으로 다시 시작하면 같은 요청으로 보냅니다.</span>
                <button className="ds-btn ds-btn--sm ds-btn--utility" type="button" disabled={!operatorToken.trim()} onClick={() => void resendPending(pending)}>같은 요청 다시 보내기</button>
                <button className="ds-btn ds-btn--sm ds-btn--utility" type="button" onClick={() => dismissPending(pending)}>알림 닫기</button>
              </div>
            )) : null}
            <div className="ds-row" style={{ flexWrap: "wrap" }}><button className="ds-btn ds-btn--primary" type="submit" disabled={source !== "live" || mutation.busy !== null || !operatorToken.trim() || !providerReady}>{mutation.busy === "create" ? "등록 중…" : "분석 시작"}</button><span className="ds-hint" style={!providerReady ? { color: "var(--ds-danger)" } : undefined}>{!providerReady ? "키가 설정된 AI 서비스를 선택해야 실행할 수 있습니다." : !operatorToken.trim() ? "분석을 시작하려면 관리자 인증이 필요합니다." : "확인 창에서 한 번 더 확인한 뒤 대기열에 등록합니다."}</span></div>
          </form>
        )}
      </div>

      <div className="ds-card">
        <div className="ds-row" style={{ marginBottom: "var(--ds-space-sm)" }}><span className="ds-prose-title">보고서 조회</span>{lookup.status === "failed" ? <ToneBadge tone="fail">조회 실패</ToneBadge> : null}</div>
        <form className="ds-row" style={{ flexWrap: "wrap" }} onSubmit={(event) => { event.preventDefault(); void runLookup(lookupTicker); }}><input className="ds-input" style={{ maxWidth: 260 }} value={lookupTicker} onChange={(event) => setLookup((previous) => ({ ...previous, ticker: event.target.value }))} placeholder="종목코드 또는 미국 종목 기호" /><button className="ds-btn ds-btn--secondary" type="submit" disabled={lookup.status === "loading"}>{lookup.status === "loading" ? <RefreshCw className="ds-icon ds-icon--sm" /> : <Search className="ds-icon ds-icon--sm" />} 조회</button><span className="ds-hint">최근 보고서를 3건까지 보여 줍니다.</span></form>
        {lookup.status === "idle" ? null : lookup.status === "failed" ? (
          <div className="ds-empty" style={{ marginTop: "var(--ds-space-md)" }}>
            보고서를 조회하지 못했습니다.{" "}
            <button className="ds-btn ds-btn--sm ds-btn--utility" type="button" onClick={() => void runLookup(lookup.queriedTicker ?? lookupTicker)}>다시 시도</button>
          </div>
        ) : lookup.items.length === 0 && lookup.status !== "loading" ? <div className="ds-empty" style={{ marginTop: "var(--ds-space-md)" }}>&ldquo;{lookup.queriedTicker ? tickerText(lookup.queriedTicker) : ""}&rdquo; 저장된 보고서가 없습니다.</div> : <div className="ds-grid-3" style={{ marginTop: "var(--ds-space-md)" }}>{lookup.items.map((item) => <div key={`${item.run_id}-${item.analysis_date}`} className="ds-card ds-card--sunken"><div className="ds-row"><strong>{tickerText(item.ticker)}</strong><span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>{item.analysis_date}</span>{signalBadge(item.signal)}</div><p className="ds-prose-sm">{item.trade_plan?.executive_summary ?? item.thesis?.summary ?? item.research_plan?.recommendation ?? "요약 없음"}</p><div className="ds-row" style={{ flexWrap: "wrap" }}>{item.report_available ? <a className="ds-link ds-data-sm" href={tradingAgentsReportHtmlPath(item.run_id)} target="_blank" rel="noreferrer">보고서 보기</a> : null}{item.report_docx_available ? <a className="ds-link ds-data-sm" href={tradingAgentsReportDocxPath(item.run_id)} target="_blank" rel="noreferrer">Word</a> : null}{item.structured_report_available ? <a className="ds-link ds-data-sm" href={tradingAgentsStructuredReportPath(item.run_id)} target="_blank" rel="noreferrer">분석 자료(JSON)</a> : null}</div></div>)}</div>}
      </div>
    </BoardShell>
  );
}
