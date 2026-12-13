import { screenText } from "@/lib/api/client";
import { apiDelete, apiGet, apiPost, getStoredExecutionBroker } from "./client";
import { type WatchBotWorkspaceKind } from "@/lib/watch-bot-profile";
import {
  isUncertainWatchBotCreateError,
  promoteWatchBotIntentKey,
  watchBotCreateIntentKey,
  watchBotCreateIntents,
  WatchBotServerRejectionError,
} from "@/lib/watch-bot/create-intent";
import type { WatchBotExecutionCapabilities } from "@/lib/watch-bot/execution-capabilities";
import type {
  UpsertWatchBotJobRequest,
  WatchBotDashboardData,
  WatchBotIndicatorSeriesData,
  WatchBotJobSummary,
  WatchBotKillSwitchData,
  WatchBotNotificationSettings,
  WatchBotNotificationSettingsUpdate,
  WatchBotPersistedJob,
  WatchBotStockDetailData,
  WatchBotJournalEntry,
  UpsertWatchBotJournalRequest,
  WatchBotWorkspaceSettingsData,
  UpdateWatchBotWorkspaceSettingsRequest,
} from "@/types/watch-bot";

interface WatchBotEnvelope<T> {
  status: "success" | "error";
  data?: T;
  message?: string;
}

interface WatchBotJobListData {
  user_id: string;
  mode: string;
  workspace_kind: "dry-run" | "live-order";
  jobs: WatchBotJobSummary[];
}

interface WatchBotWorkspaceFile {
  user_id: string;
  mode: string;
  workspace_kind: "dry-run" | "live-order";
  kill_switch: boolean;
  updated_at?: string;
}

// 표준 봉투 해제: status=success && data 존재 시 data 반환, 아니면 서버 message
// (없으면 fallback)로 throw. 삭제처럼 data를 요구하지 않는 응답은 별도 처리한다.
function unwrapEnvelope<T>(
  response: WatchBotEnvelope<T>,
  fallbackMessage: string,
): T {
  if (response.status !== "success" || !response.data) {
    throw new WatchBotServerRejectionError(screenText(response.message, fallbackMessage));
  }
  return response.data;
}

// The engine keeps USD ledger values as fixed-point integers (four decimals)
// so broker prices and PnL never collapse to whole dollars. API consumers use
// display currency units, therefore this boundary is the single conversion
// point. Market/display price fields are already f64 and are intentionally not
// scaled here.
function ledgerScale(value?: number | null): number {
  return Number.isFinite(value) && (value ?? 0) > 0 ? Number(value) : 1;
}

function fromLedger(value: number, scale: number): number;
function fromLedger(value: number | null | undefined, scale: number): number | null | undefined;
function fromLedger(
  value: number | null | undefined,
  scale: number,
): number | null | undefined {
  return value == null ? value : value / scale;
}

function normalizeAccount<T extends WatchBotPersistedJob["account"]>(
  account: T | undefined,
  scale: number,
): T {
  if (!account) return account as unknown as T;
  return {
    ...account,
    deposit: fromLedger(account.deposit, scale),
    purchase_amount: fromLedger(account.purchase_amount, scale),
    eval_amount: fromLedger(account.eval_amount, scale),
    total_eval: fromLedger(account.total_eval, scale),
    available_cash: fromLedger(account.available_cash, scale),
    total_equity: fromLedger(account.total_equity, scale),
  };
}

function normalizePerformance<T extends WatchBotPersistedJob["performance"]>(
  performance: T | undefined,
  scale: number,
): T {
  if (!performance) return performance as unknown as T;
  return {
    ...performance,
    initial_capital: fromLedger(performance.initial_capital, scale),
    current_equity: fromLedger(performance.current_equity, scale),
    cash_balance: fromLedger(performance.cash_balance, scale),
    position_value: fromLedger(performance.position_value, scale),
    realized_pnl: fromLedger(performance.realized_pnl, scale),
    unrealized_pnl: fromLedger(performance.unrealized_pnl, scale),
    total_pnl: fromLedger(performance.total_pnl, scale),
    day_start_equity: fromLedger(performance.day_start_equity, scale),
    peak_equity: fromLedger(performance.peak_equity, scale),
    cost_reserve: fromLedger(performance.cost_reserve, scale),
  };
}

function normalizeStockRuntime<T extends WatchBotPersistedJob["stocks"][number]>(
  stock: T,
  scale: number,
): T {
  return {
    ...stock,
    holding_eval_amount: fromLedger(stock.holding_eval_amount, scale),
    holding_purchase_amount: fromLedger(stock.holding_purchase_amount, scale),
    strategy_cost_amount: fromLedger(stock.strategy_cost_amount, scale),
    strategy_market_value: fromLedger(stock.strategy_market_value, scale),
    strategy_realized_pnl: fromLedger(stock.strategy_realized_pnl, scale),
    strategy_cost_reserve: fromLedger(stock.strategy_cost_reserve, scale),
    strategy_unrealized_pnl: fromLedger(stock.strategy_unrealized_pnl, scale),
    curve_base_price: fromLedger(stock.curve_base_price, scale),
  };
}

function normalizeJob(job: WatchBotPersistedJob): WatchBotPersistedJob {
  const scale = ledgerScale(job.money_scale);
  return {
    ...job,
    money_scale: scale,
    account: normalizeAccount(job.account, scale),
    performance: normalizePerformance(job.performance, scale),
    equity_curve: (job.equity_curve ?? []).map((point) => ({
      ...point,
      equity: fromLedger(point.equity, scale),
      cash: fromLedger(point.cash, scale),
      position_value: fromLedger(point.position_value, scale),
      realized_pnl: fromLedger(point.realized_pnl, scale),
      unrealized_pnl: fromLedger(point.unrealized_pnl, scale),
      total_pnl: fromLedger(point.total_pnl, scale),
    })),
    symbol_curves: Object.fromEntries(
      Object.entries(job.symbol_curves ?? {}).map(([symbol, points]) => [
        symbol,
        Object.fromEntries(
          Object.entries(points).map(([timestamp, value]) => [
            timestamp,
            fromLedger(value, scale),
          ]),
        ),
      ]),
    ),
    fills: (job.fills ?? []).map((fill) => ({
      ...fill,
      price: fromLedger(fill.price, scale),
      amount: fromLedger(fill.amount, scale),
      gross_amount: fromLedger(fill.gross_amount, scale),
      fee_amount: fromLedger(fill.fee_amount, scale),
      tax_amount: fromLedger(fill.tax_amount, scale),
      estimated_fee_amount: fromLedger(fill.estimated_fee_amount, scale),
      estimated_tax_amount: fromLedger(fill.estimated_tax_amount, scale),
      slippage_amount: fromLedger(fill.slippage_amount, scale),
      realized_pnl: fromLedger(fill.realized_pnl, scale),
    })),
    stocks: (job.stocks ?? []).map((stock) => normalizeStockRuntime(stock, scale)),
  };
}

function normalizeSummary(job: WatchBotJobSummary): WatchBotJobSummary {
  const scale = ledgerScale(job.money_scale);
  return {
    ...job,
    money_scale: scale,
    account: normalizeAccount(job.account, scale),
    performance: normalizePerformance(job.performance, scale),
    equity_tail: job.equity_tail?.map((point) => ({
      ...point,
      equity: fromLedger(point.equity, scale),
    })),
  };
}

function normalizeDashboard(data: WatchBotDashboardData): WatchBotDashboardData {
  const scale = ledgerScale(data.money_scale);
  return {
    ...data,
    money_scale: scale,
    account: normalizeAccount(data.account, scale),
    account_sources: (data.account_sources ?? []).map((source) => {
      const sourceScale = ledgerScale(source.money_scale);
      return {
        ...source,
        money_scale: sourceScale,
        snapshot: normalizeAccount(source.snapshot, sourceScale),
      };
    }),
    portfolio_positions: (data.portfolio_positions ?? []).map((position) => {
      const positionScale = ledgerScale(position.money_scale);
      return {
        ...position,
        money_scale: positionScale,
        // A missing amount stays unknown (formatMoney shows "-"), never 0.
        avg_price: fromLedger(position.avg_price, positionScale) ?? null,
        current_price: fromLedger(position.current_price, positionScale) ?? null,
        eval_amount: fromLedger(position.eval_amount, positionScale) ?? null,
      };
    }),
    performance: normalizePerformance(data.performance, scale),
    equity_tail: data.equity_tail?.map((point) => ({
      ...point,
      equity: fromLedger(point.equity, scale),
    })),
    jobs: (data.jobs ?? []).map(normalizeSummary),
    stocks: (data.stocks ?? []).map((stock) => ({
      ...stock,
      money_scale: ledgerScale(stock.money_scale),
      strategy_unrealized_pnl: fromLedger(
        stock.strategy_unrealized_pnl,
        ledgerScale(stock.money_scale),
      ),
    })),
  };
}

function normalizeStockDetail(
  data: WatchBotStockDetailData,
): WatchBotStockDetailData {
  const scale = ledgerScale(data.money_scale);
  return {
    ...data,
    money_scale: scale,
    stock: normalizeStockRuntime(data.stock, scale),
    performance: normalizePerformance(data.performance, scale),
    fills: (data.fills ?? []).map((fill) => ({
      ...fill,
      price: fromLedger(fill.price, scale),
      amount: fromLedger(fill.amount, scale),
      gross_amount: fromLedger(fill.gross_amount, scale),
      fee_amount: fromLedger(fill.fee_amount, scale),
      tax_amount: fromLedger(fill.tax_amount, scale),
      estimated_fee_amount: fromLedger(fill.estimated_fee_amount, scale),
      estimated_tax_amount: fromLedger(fill.estimated_tax_amount, scale),
      slippage_amount: fromLedger(fill.slippage_amount, scale),
      realized_pnl: fromLedger(fill.realized_pnl, scale),
    })),
    order_timeline: data.order_timeline ?? [],
    journal_entries: data.journal_entries ?? [],
  };
}

interface WatchBotWorkspaceEndpoint {
  prefix: "/api/auto-trading/dry-run" | "/api/auto-trading/live-order";
  executionProfile: "paper" | "prod";
}

const WATCH_BOT_WORKSPACES: Record<
  WatchBotWorkspaceKind,
  WatchBotWorkspaceEndpoint
> = {
  "dry-run": {
    prefix: "/api/auto-trading/dry-run",
    executionProfile: "paper",
  },
  "live-order": {
    prefix: "/api/auto-trading/live-order",
    executionProfile: "prod",
  },
};

/** API prefix와 execution_profile의 유일한 파생 지점. */
export function watchBotWorkspaceEndpoint(
  kind: WatchBotWorkspaceKind,
): WatchBotWorkspaceEndpoint {
  return WATCH_BOT_WORKSPACES[kind];
}

function watchBotQuery(kind: WatchBotWorkspaceKind): string {
  const workspace = watchBotWorkspaceEndpoint(kind);
  const params = new URLSearchParams({
    execution_provider: getStoredExecutionBroker(),
    execution_profile: workspace.executionProfile,
  });
  return `?${params.toString()}`;
}

export async function getWatchBotExecutionCapabilities(
  kind: WatchBotWorkspaceKind,
  provider: string,
  market: "kr" | "us",
): Promise<WatchBotExecutionCapabilities> {
  const params = new URLSearchParams({ execution_provider: provider, market });
  const response = await apiGet<WatchBotEnvelope<WatchBotExecutionCapabilities>>(
    `${watchBotWorkspaceEndpoint(kind).prefix}/execution-capabilities?${params}`,
  );
  const data = unwrapEnvelope(response, "주문 설정 조회 실패");
  if (typeof data.slicing !== "boolean" || typeof data.cancel !== "boolean" ||
    !Array.isArray(data.venue_candidates) ||
    !data.venue_candidates.every(venue => venue === "KRX" || venue === "NXT")) {
    throw new Error("주문 설정 조회 실패");
  }
  return data;
}

export async function getWatchBotDashboard(
  kind: WatchBotWorkspaceKind,
): Promise<WatchBotDashboardData> {
  const workspace = watchBotWorkspaceEndpoint(kind);
  const response = await apiGet<WatchBotEnvelope<WatchBotDashboardData>>(
    `${workspace.prefix}/dashboard${watchBotQuery(kind)}`,
  );
  return normalizeDashboard(unwrapEnvelope(response, "자동매매 대시보드 조회 실패"));
}

export async function listWatchBotJobs(
  kind: WatchBotWorkspaceKind,
): Promise<WatchBotJobSummary[]> {
  const workspace = watchBotWorkspaceEndpoint(kind);
  const response = await apiGet<WatchBotEnvelope<WatchBotJobListData>>(
    `${workspace.prefix}/jobs${watchBotQuery(kind)}`,
  );
  return unwrapEnvelope(response, "자동매매 작업 목록 조회 실패").jobs.map(
    normalizeSummary,
  );
}

export async function getWatchBotJob(
  kind: WatchBotWorkspaceKind,
  jobId: string,
): Promise<WatchBotPersistedJob> {
  const workspace = watchBotWorkspaceEndpoint(kind);
  const response = await apiGet<WatchBotEnvelope<WatchBotPersistedJob>>(
    `${workspace.prefix}/jobs/${encodeURIComponent(jobId)}${watchBotQuery(kind)}`,
  );
  return normalizeJob(unwrapEnvelope(response, "자동매매 작업 조회 실패"));
}

export async function upsertWatchBotJob(
  kind: WatchBotWorkspaceKind,
  request: UpsertWatchBotJobRequest,
): Promise<WatchBotPersistedJob> {
  const workspace = watchBotWorkspaceEndpoint(kind);
  const broker = getStoredExecutionBroker();
  const isCreate = !(request.id ?? "").trim();

  if (!isCreate) {
    const { client_request_id: _omitted, ...updateRequest } = request;
    void _omitted;
    const response = await apiPost<WatchBotEnvelope<WatchBotPersistedJob>>(
      `${workspace.prefix}/jobs`,
      {
        ...updateRequest,
        execution_provider: broker,
        execution_profile: workspace.executionProfile,
      },
    );
    return normalizeJob(unwrapEnvelope(response, "자동매매 작업 저장 실패"));
  }

  const explicitKey = request.client_request_id?.trim() || null;
  const managedIntentKey = explicitKey
    ? null
    : watchBotCreateIntentKey(kind, broker, request);
  const clientRequestId =
    explicitKey ?? watchBotCreateIntents.acquire(managedIntentKey!);
  try {
    const response = await apiPost<WatchBotEnvelope<WatchBotPersistedJob>>(
      `${workspace.prefix}/jobs`,
      {
        ...request,
        client_request_id: clientRequestId,
        execution_provider: broker,
        execution_profile: workspace.executionProfile,
      },
    );
    const saved = normalizeJob(unwrapEnvelope(response, "자동매매 작업 저장 실패"));
    if (managedIntentKey) watchBotCreateIntents.release(managedIntentKey);
    return saved;
  } catch (error) {
    if (managedIntentKey && !isUncertainWatchBotCreateError(error)) {
      watchBotCreateIntents.release(managedIntentKey);
    }
    throw error;
  }
}

// G4 — dry→live 수동 승격. live UI(3004)가 dry 워크스페이스를 cross-prefix로 읽고,
// 선택한 dry 잡의 config를 그대로 복제해 live에 비활성으로 생성한다(검증 안 된 전략의
// 실계좌 진입을 사용자가 명시적으로 승격하게 하는 안전장치).
export async function getPromotableDryJobs(
  sourceKind: WatchBotWorkspaceKind,
): Promise<WatchBotJobSummary[]> {
  if (sourceKind !== "dry-run") {
    throw new Error("실전 전환 후보는 모의 작업에서만 고릅니다");
  }
  const source = watchBotWorkspaceEndpoint(sourceKind);
  const response = await apiGet<WatchBotEnvelope<WatchBotDashboardData>>(
    `${source.prefix}/dashboard${watchBotQuery(sourceKind)}`,
  );
  const data = unwrapEnvelope(response, "승격 후보 조회 실패");
  if (!Array.isArray(data.jobs)) throw new Error("승격 후보 조회 실패");
  return data.jobs.map(normalizeSummary);
}

export async function promoteDryJobToLive(
  sourceKind: WatchBotWorkspaceKind,
  targetKind: WatchBotWorkspaceKind,
  dryJobId: string,
): Promise<WatchBotPersistedJob> {
  if (sourceKind !== "dry-run" || targetKind !== "live-order") {
    throw new Error("실전 전환은 모의 작업에서 실전 작업으로만 할 수 있습니다");
  }
  const source = watchBotWorkspaceEndpoint(sourceKind);
  const detail = await apiGet<WatchBotEnvelope<WatchBotPersistedJob>>(
    `${source.prefix}/jobs/${encodeURIComponent(dryJobId)}${watchBotQuery(sourceKind)}`,
  );
  const c = unwrapEnvelope(detail, "모의 작업 조회 실패").config;
  // Clone the dry config into a fresh, *disabled* live job. Spread the whole
  // config (no hand-maintained field list) so any config field added later is
  // carried over automatically; only fields that must differ dry→live are
  // stripped/overridden below. The backend derives workspace_kind=live-order
  // from the live API prefix and re-derives dry_run/execution_profile from it,
  // and its serde deserialization ignores unknown fields, so carried-over
  // fields are never rejected.
  /* eslint-disable @typescript-eslint/no-unused-vars -- rest destructuring strips dry-only fields; the named bindings are dropped on purpose */
  const {
    // Server-managed: the backend mints a fresh live job id (id="") and stamps
    // its own created_at/updated_at — never replay the dry job's values.
    id: _dryId,
    created_at: _dryCreatedAt,
    updated_at: _dryUpdatedAt,
    // Intentionally dropped (as before the refactor): upsertWatchBotJob always
    // overwrites both from the live workspace (stored broker + prod profile),
    // so the dry job's paper-profile values must not leak into the request.
    execution_provider: _dryExecutionProvider,
    execution_profile: _dryExecutionProfile,
    // Config models "absent" as null; the upsert request models it as undefined.
    builder_state: dryBuilderState,
    ...carried
  } = c;
  /* eslint-enable @typescript-eslint/no-unused-vars */
  const intentKey = promoteWatchBotIntentKey(sourceKind, targetKind, dryJobId);
  const clientRequestId = watchBotCreateIntents.acquire(intentKey);
  const request: UpsertWatchBotJobRequest = {
    ...carried,
    id: "",
    client_request_id: clientRequestId,
    name: `${c.name} (승격)`,
    builder_state: dryBuilderState ?? undefined,
    // Safety gate: the promoted job lands in live *disabled* and unconfirmed —
    // the user must explicitly start it with live confirmation.
    dry_run: false,
    enabled: false,
    live_confirmed: false,
  };
  try {
    const created = await upsertWatchBotJob(targetKind, request);
    watchBotCreateIntents.release(intentKey);
    return created;
  } catch (error) {
    if (!isUncertainWatchBotCreateError(error)) {
      watchBotCreateIntents.release(intentKey);
    }
    throw error;
  }
}

export async function deleteWatchBotJob(
  kind: WatchBotWorkspaceKind,
  jobId: string,
): Promise<void> {
  const workspace = watchBotWorkspaceEndpoint(kind);
  const response = await apiDelete<WatchBotEnvelope<{ job_id: string }>>(
    `${workspace.prefix}/jobs/${encodeURIComponent(jobId)}${watchBotQuery(kind)}`,
  );
  if (response.status !== "success") {
    throw new Error(screenText(response.message, "자동매매 작업 삭제 실패"));
  }
}

async function postJobAction(
  kind: WatchBotWorkspaceKind,
  jobId: string,
  action: "start" | "stop" | "run-now",
  liveConfirmed: boolean = false,
): Promise<WatchBotPersistedJob> {
  const workspace = watchBotWorkspaceEndpoint(kind);
  const response = await apiPost<WatchBotEnvelope<WatchBotPersistedJob>>(
    `${workspace.prefix}/jobs/${encodeURIComponent(jobId)}/${action}`,
    {
      live_confirmed: liveConfirmed,
      execution_provider: getStoredExecutionBroker(),
      execution_profile: workspace.executionProfile,
    },
  );
  return normalizeJob(unwrapEnvelope(response, "자동매매 작업 제어 실패"));
}

export function startWatchBotJob(
  kind: WatchBotWorkspaceKind,
  jobId: string,
  liveConfirmed: boolean = false,
) {
  return postJobAction(kind, jobId, "start", liveConfirmed);
}

export function stopWatchBotJob(kind: WatchBotWorkspaceKind, jobId: string) {
  return postJobAction(kind, jobId, "stop", false);
}

export function runWatchBotJobNow(
  kind: WatchBotWorkspaceKind,
  jobId: string,
  liveConfirmed: boolean = false,
) {
  return postJobAction(kind, jobId, "run-now", liveConfirmed);
}

export async function getWatchBotStockDetail(
  kind: WatchBotWorkspaceKind,
  jobId: string,
  stockCode: string,
): Promise<WatchBotStockDetailData> {
  const workspace = watchBotWorkspaceEndpoint(kind);
  const response = await apiGet<WatchBotEnvelope<WatchBotStockDetailData>>(
    `${workspace.prefix}/jobs/${encodeURIComponent(jobId)}/stocks/${encodeURIComponent(stockCode)}${watchBotQuery(kind)}`,
  );
  return normalizeStockDetail(
    unwrapEnvelope(response, "자동매매 종목 상세 조회 실패"),
  );
}

/** Read-only strategy indicator lines for the stock chart (frozen strategy + cached bars). */
export async function getWatchBotIndicatorSeries(
  kind: WatchBotWorkspaceKind,
  jobId: string,
  stockCode: string,
  timeframe: string,
  options?: { signal?: AbortSignal },
): Promise<WatchBotIndicatorSeriesData> {
  const workspace = watchBotWorkspaceEndpoint(kind);
  const response = await apiGet<WatchBotEnvelope<WatchBotIndicatorSeriesData>>(
    `${workspace.prefix}/jobs/${encodeURIComponent(jobId)}/stocks/${encodeURIComponent(stockCode)}/indicator-series${watchBotQuery(kind)}&timeframe=${encodeURIComponent(timeframe)}`,
    options,
  );
  return unwrapEnvelope(response, "전략 지표선 조회 실패");
}

export async function upsertWatchBotJournal(
  kind: WatchBotWorkspaceKind,
  jobId: string,
  request: UpsertWatchBotJournalRequest,
): Promise<WatchBotJournalEntry> {
  const workspace = watchBotWorkspaceEndpoint(kind);
  const response = await apiPost<WatchBotEnvelope<WatchBotJournalEntry>>(
    `${workspace.prefix}/jobs/${encodeURIComponent(jobId)}/journal`,
    request,
  );
  return unwrapEnvelope(response, "트레이드 저널 저장 실패");
}

export async function decideWatchBotApproval(
  jobId: string,
  candidateId: string,
  decision: "approve" | "reject",
  quantity?: number,
  note?: string,
) {
  const workspace = watchBotWorkspaceEndpoint("live-order");
  const response = await apiPost<WatchBotEnvelope<unknown>>(
    `${workspace.prefix}/jobs/${encodeURIComponent(jobId)}/approvals/${encodeURIComponent(candidateId)}`,
    { decision, quantity, note },
  );
  return unwrapEnvelope(response, "주문 후보 승인 처리 실패");
}

export async function admitWatchBotApprovalPolicy(
  jobId: string,
  approvalMode: "manual" | "automatic",
) {
  const workspace = watchBotWorkspaceEndpoint("live-order");
  const response = await apiPost<WatchBotEnvelope<WatchBotJobSummary>>(
    `${workspace.prefix}/jobs/${encodeURIComponent(jobId)}/approval-policy`,
    { approval_mode: approvalMode },
  );
  return unwrapEnvelope(response, "레거시 승인 정책 확정 실패");
}

export async function admitWatchBotOwnership(
  jobId: string,
  stockCode: string,
  decision: "owned" | "not_owned",
  quantity?: number,
  avgEntryPrice?: number,
  confirmScope = decision === "owned",
  executionProvider?: string,
  executionProfile?: string,
) {
  const workspace = watchBotWorkspaceEndpoint("live-order");
  const response = await apiPost<WatchBotEnvelope<unknown>>(
    `${workspace.prefix}/jobs/${encodeURIComponent(jobId)}/ownership/${encodeURIComponent(stockCode)}`,
    {
      decision,
      quantity,
      avg_entry_price: avgEntryPrice,
      confirm_scope: confirmScope,
      execution_provider: executionProvider,
      execution_profile: executionProfile,
    },
  );
  return unwrapEnvelope(response, "작업 소유권 확정 실패");
}

export async function getWatchBotKillSwitch(
  kind: WatchBotWorkspaceKind,
): Promise<WatchBotKillSwitchData> {
  const workspace = watchBotWorkspaceEndpoint(kind);
  const response = await apiGet<WatchBotEnvelope<WatchBotKillSwitchData>>(
    `${workspace.prefix}/kill-switch${watchBotQuery(kind)}`,
  );
  return unwrapEnvelope(response, "킬 스위치 상태 조회 실패");
}

export async function setWatchBotKillSwitch(
  kind: WatchBotWorkspaceKind,
  enabled: boolean,
): Promise<WatchBotWorkspaceFile> {
  const workspace = watchBotWorkspaceEndpoint(kind);
  const response = await apiPost<WatchBotEnvelope<WatchBotWorkspaceFile>>(
    `${workspace.prefix}/kill-switch`,
    {
      enabled,
      execution_provider: getStoredExecutionBroker(),
      execution_profile: workspace.executionProfile,
    },
  );
  return unwrapEnvelope(response, "킬 스위치 갱신 실패");
}

export async function getWatchBotSettings(
  kind: WatchBotWorkspaceKind,
): Promise<WatchBotWorkspaceSettingsData> {
  const workspace = watchBotWorkspaceEndpoint(kind);
  const response = await apiGet<
    WatchBotEnvelope<WatchBotWorkspaceSettingsData>
  >(`${workspace.prefix}/settings${watchBotQuery(kind)}`);
  return unwrapEnvelope(response, "워크스페이스 설정 조회 실패");
}

export async function updateWatchBotSettings(
  kind: WatchBotWorkspaceKind,
  request: UpdateWatchBotWorkspaceSettingsRequest,
): Promise<WatchBotWorkspaceSettingsData> {
  const workspace = watchBotWorkspaceEndpoint(kind);
  const response = await apiPost<
    WatchBotEnvelope<WatchBotWorkspaceSettingsData>
  >(`${workspace.prefix}/settings`, {
    ...request,
    execution_provider: getStoredExecutionBroker(),
    execution_profile: workspace.executionProfile,
  });
  return unwrapEnvelope(response, "워크스페이스 설정 저장 실패");
}

export async function rebaseWatchBotProtection(kind: WatchBotWorkspaceKind, jobId: string, stockCode: string, reason: string) {
  const workspace = watchBotWorkspaceEndpoint(kind);
  const response = await apiPost<WatchBotEnvelope<WatchBotPersistedJob>>(
    `${workspace.prefix}/jobs/${encodeURIComponent(jobId)}/protect-rebase/${encodeURIComponent(stockCode)}`,
    { reason },
  );
  return unwrapEnvelope(response, "보호 추적 재기준 실패");
}

export async function getWatchBotNotificationSettings(
  kind: WatchBotWorkspaceKind,
): Promise<WatchBotNotificationSettings> {
  const workspace = watchBotWorkspaceEndpoint(kind);
  const response = await apiGet<WatchBotEnvelope<WatchBotNotificationSettings>>(
    `${workspace.prefix}/notification-settings${watchBotQuery(kind)}`,
  );
  return unwrapEnvelope(response, "외부 알림 설정 조회 실패");
}

export async function updateWatchBotNotificationSettings(
  kind: WatchBotWorkspaceKind,
  update: WatchBotNotificationSettingsUpdate,
): Promise<WatchBotNotificationSettings> {
  const workspace = watchBotWorkspaceEndpoint(kind);
  const response = await apiPost<WatchBotEnvelope<WatchBotNotificationSettings>>(
    `${workspace.prefix}/notification-settings`,
    update,
  );
  return unwrapEnvelope(response, "외부 알림 설정 저장 실패");
}
