import { apiGet, apiPost, buildApiUrl } from "./client";

export interface TradingAgentsVariableRecord {
  name: string;
  value: string;
  fields: Record<string, string | number | null>;
}

export interface TradingAgentsMaxLossAssumption {
  price_move?: number | null;
  percent_from_entry?: number | null;
}

export interface TradingAgentsTradePlan {
  trader_action?: string | null;
  entry_price?: number | null;
  stop_loss?: number | null;
  position_sizing?: string | null;
  portfolio_rating?: string | null;
  price_target?: number | null;
  time_horizon?: string | null;
  executive_summary?: string | null;
}

export interface TradingAgentsStructuredTradePlan extends TradingAgentsTradePlan {
  action_now?: string | null;
  take_profit?: number | null;
  position_sizing_hint?: string | null;
  size_bias?: string | null;
  confidence?: string | null;
  invalidators?: string[];
  required_confirmations?: string[];
  strategic_actions?: string | null;
}

export interface TradingAgentsResearchPlan {
  recommendation?: string | null;
  strategic_actions?: string | null;
}

export interface TradingAgentsStructuredThesis {
  summary?: string | null;
  recommendation?: string | null;
  portfolio_rating?: string | null;
  strongest_bull_reason?: string | null;
  strongest_bear_reason?: string | null;
  decisive_factor?: string | null;
  adjacent_alternative?: string | null;
  why_not_adjacent_alternative?: string | null;
  top_reasons?: string[];
}

export interface TradingAgentsStructuredRisk {
  position_sizing_hint?: string | null;
  max_loss_assumption?: TradingAgentsMaxLossAssumption | null;
}

export interface TradingAgentsStructuredSources {
  context_bundle_id?: string | null;
  context_bundle?: {
    requested_ticker?: string | null;
    normalized_ticker?: string | null;
    analysis_date?: string | null;
    market_profile?: string | null;
    bundle_status?: string | null;
    source_count?: number | null;
    context_bundle_id?: string | null;
  };
}

export interface TradingAgentsStructuredReport {
  schema_version: number;
  report_version?: number;
  run_id?: string | null;
  ticker: string;
  ticker_aliases?: string[];
  analysis_date: string;
  generated_at?: string | null;
  market_profile?: string | null;
  signal?: string | null;
  thesis?: TradingAgentsStructuredThesis;
  trade_plan?: TradingAgentsStructuredTradePlan;
  risk?: TradingAgentsStructuredRisk;
  sources?: TradingAgentsStructuredSources;
  variables?: {
    entry?: TradingAgentsVariableRecord;
    exit?: TradingAgentsVariableRecord;
  };
}

export interface TradingAgentsReportItem {
  run_id: string;
  ticker: string;
  ticker_aliases: string[];
  analysis_date: string;
  created_at?: string | null;
  completed_at?: string | null;
  signal?: string | null;
  market_profile?: string | null;
  report_available: boolean;
  report_docx_available: boolean;
  structured_report_available?: boolean;
  research_plan: TradingAgentsResearchPlan;
  trade_plan: TradingAgentsTradePlan;
  structured_trade_plan?: TradingAgentsStructuredTradePlan;
  thesis?: TradingAgentsStructuredThesis;
  risk?: TradingAgentsStructuredRisk;
  sources?: TradingAgentsStructuredSources;
  variables: {
    entry?: TradingAgentsVariableRecord;
    exit?: TradingAgentsVariableRecord;
  };
}

export interface TradingAgentsLookupResponse {
  query: {
    ticker: string;
    analysis_date?: string | null;
  };
  count: number;
  items: TradingAgentsReportItem[];
}

export interface TradingAgentsHealthResponse {
  status: "ok" | "error" | string;
  service?: string;
  data_root?: string;
}

export interface TradingAgentsAlphaQuotaResponse {
  et_day_calls: number;
  rolling_24h_calls: number;
  rate_limit_detected_at: string | null;
  estimated_remaining: number;
  authoritative: false;
}

export const ALPHA_QUOTA_TOOLTIP =
  "공식 리셋 시각은 공개되지 않았습니다. 롤링 24시간은 커뮤니티 통설이며, 같은 키의 외부 사용은 관측할 수 없습니다.";

export function formatAlphaQuotaLabel(
  quota: TradingAgentsAlphaQuotaResponse | null,
): string {
  if (!quota) return "Alpha 관측 잔여 —/25";
  if (quota.rate_limit_detected_at) return "Alpha 한도 응답 감지 · 잔여 0/25";
  return `Alpha 관측 잔여 ${quota.estimated_remaining}/25`;
}

export interface TradingAgentsMetaOption<T extends string | number = string> {
  label: string;
  value: T;
  description?: string;
}

export interface TradingAgentsModelOption {
  label: string;
  value: string;
}

export interface TradingAgentsProviderMeta {
  label: string;
  provider: string;
  backend_url?: string | null;
  env_var?: string | null;
  models: {
    quick: TradingAgentsModelOption[];
    deep: TradingAgentsModelOption[];
  };
}

export interface TradingAgentsMetaResponse {
  providers: TradingAgentsProviderMeta[];
  analysts: TradingAgentsMetaOption<string>[];
  market_profiles: TradingAgentsMetaOption<string>[];
  research_depth_options: TradingAgentsMetaOption<number>[];
  output_languages: string[];
  defaults: {
    analysis_date: string;
    research_depth: number;
    output_language: string;
    market_profile: string;
    checkpoint_enabled: boolean;
  };
  env_status: Record<string, boolean>;
  queue_length?: number;
  announcements?: unknown;
  source_catalog?: Array<{ key: string; label: string; impact: string }>;
}

/** 실행 상태 — web/runtime_* 의 실제 대입값(queued/running/completed/failed/cancelled). */
export type TradingAgentsRunStatus =
  | "queued"
  | "running"
  | "completed"
  | "failed"
  | "cancelled"
  | (string & {});

/** 에이전트별 진행 상태 — runtime_lifecycle 의 실제 대입값. */
export type TradingAgentsAgentStatus =
  | "pending"
  | "in_progress"
  | "completed"
  | (string & {});

export interface TradingAgentsRunStats {
  llm_calls?: number;
  tool_calls?: number;
  tokens_in?: number;
  tokens_out?: number;
}

/** 실행 생성 당시 요청 페이로드 — 상세 API에서만 내려온다. */
export interface TradingAgentsRunRequest {
  ticker?: string;
  analysis_date?: string;
  analysts?: string[];
  research_depth?: number;
  llm_provider?: string;
  backend_url?: string | null;
  quick_model?: string;
  deep_model?: string;
  market_profile?: string;
  output_language?: string;
  checkpoint_enabled?: boolean;
  clear_checkpoints?: boolean;
  google_thinking_level?: string | null;
  openai_reasoning_effort?: string | null;
  anthropic_effort?: string | null;
  asset_type?: string;
}

export interface TradingAgentsCreateRunRequest {
  ticker: string;
  analysis_date: string;
  analysts: string[];
  research_depth: number;
  llm_provider: string;
  backend_url: string | null;
  quick_model: string;
  deep_model: string;
  market_profile: string;
  output_language: string;
  checkpoint_enabled: boolean;
  clear_checkpoints: boolean;
  google_thinking_level?: string | null;
  openai_reasoning_effort?: string | null;
  anthropic_effort?: string | null;
  /** 제출 1회마다 하나 — 같은 번호의 재전송은 서버가 새 실행을 만들지 않는다(SW-P23-F2). */
  client_request_id?: string | null;
}

export interface TradingAgentsReportSection {
  title: string;
  markdown: string;
  html: string;
  docx_file?: string | null;
  docx_download_url?: string | null;
}

export interface TradingAgentsRunMessage {
  type?: string;
  /** 서버(SW-P23) 기준 UTC ISO 문자열. 존 없는 옛 값·null 은 화면에서 「—」. */
  timestamp?: string | null;
  content?: string;
  [key: string]: unknown;
}

/** 목록 DTO에는 상태·메타·진행도·큐만 있고 원문/HTML/섹션은 없다. */
export interface TradingAgentsSourceRecovery {
  status?: string;
  recovery_required?: boolean;
  ready_for_controlled_probe?: boolean;
  last_sent_at?: string | null;
  next_eligible_at?: string | null;
  last_result?: string | null;
  last_status_code?: number | null;
  stale?: boolean;
}

export interface TradingAgentsRunSummary {
  run_id: string;
  status: TradingAgentsRunStatus;
  created_at?: string | null;
  started_at?: string | null;
  completed_at?: string | null;
  ticker: string;
  analysis_date?: string | null;
  asset_type?: string | null;
  market_profile?: string | null;
  selected_analysts?: string[];
  /** 키는 한국어 에이전트 이름("시장 분석가" 등), 값은 pending/in_progress/completed. */
  agent_status?: Record<string, TradingAgentsAgentStatus>;
  stats?: TradingAgentsRunStats | null;
  queue_position?: number | null;
  current_report_section?: string | null;
}

/** 선택된 실행의 상세 DTO. Markdown/HTML/섹션 직렬화는 이 API에만 허용한다. */
export interface TradingAgentsRun extends TradingAgentsRunSummary {
  signal?: string | null;
  wall_time_summary?: string | null;
  error?: string | null;
  checkpoint_note?: string | null;
  request?: TradingAgentsRunRequest | null;
  context_bundle_status?: string | null;
  context_bundle_summary?: string | null;
  context_bundle_source_status?: Record<string, string>;
  context_bundle_recovery?: Record<string, TradingAgentsSourceRecovery>;
  current_report_markdown?: string | null;
  messages?: TradingAgentsRunMessage[];
  messages_tail?: TradingAgentsRunMessage[];
  tool_calls_tail?: Array<Record<string, unknown>>;
  report_file?: string | null;
  report_docx_file?: string | null;
  structured_report_file?: string | null;
  report_sections?: Record<string, TradingAgentsReportSection>;
  individual_report_sections?: Record<string, TradingAgentsReportSection>;
  /** 업스트림 기준 상대경로(`/api/runs/...`) — 게이트웨이 경유 시 `tradingAgentsReport*Path` 를 쓸 것. */
  report_download_url?: string | null;
  report_docx_download_url?: string | null;
  structured_report_url?: string | null;
}

export function formatSecRecoveryStatus(
  recovery: TradingAgentsSourceRecovery | undefined,
  formatTime: (value?: string | null) => string = (value) => value ?? "—",
): string {
  if (recovery?.recovery_required) {
    return `복구 대기 · 다음 통제 ${formatTime(recovery.next_eligible_at)}`;
  }
  return recovery?.status ?? "—";
}

export interface TradingAgentsRunMutationResponse {
  ok?: boolean;
  reason?: string;
  run_id?: string;
  status?: string;
  [key: string]: unknown;
}

export interface TradingAgentsWatchJobRequest {
  targets: Array<"dry" | "live">;
  execution_provider: "kis" | "kiwoom" | "ls" | "toss";
  quantity_per_trade: number;
  /** 응답을 못 받은 요청을 다시 보낼 때 같은 번호를 쓰면 서버가 처음 결과를 돌려준다. */
  client_request_id?: string;
}

export interface TradingAgentsWatchJobResult {
  target: "dry" | "live";
  ok: boolean;
  status_code?: number | null;
  message?: string | null;
  job?: unknown;
}

export interface TradingAgentsWatchJobResponse {
  status: string;
  run_id: string;
  results: TradingAgentsWatchJobResult[];
}

export async function lookupTradingAgentsReports(params: {
  ticker: string;
  analysisDate?: string;
  limit?: number;
}): Promise<TradingAgentsLookupResponse> {
  const search = new URLSearchParams();
  search.set("ticker", params.ticker);
  if (params.analysisDate) {
    search.set("analysis_date", params.analysisDate);
  }
  search.set("limit", String(params.limit ?? 3));
  return apiGet<TradingAgentsLookupResponse>(
    `/api/trading-agents/reports/lookup?${search.toString()}`,
  );
}

export async function getTradingAgentsHealth(): Promise<TradingAgentsHealthResponse> {
  return apiGet<TradingAgentsHealthResponse>("/api/trading-agents/health");
}

export async function getTradingAgentsMeta(): Promise<TradingAgentsMetaResponse> {
  return apiGet<TradingAgentsMetaResponse>("/api/trading-agents/meta");
}

export async function getTradingAgentsAlphaQuota(): Promise<TradingAgentsAlphaQuotaResponse> {
  return apiGet<TradingAgentsAlphaQuotaResponse>(
    "/api/trading-agents/alpha-vantage/quota",
  );
}

/** 실행 큐/내역 요약 목록. */
export async function listTradingAgentsRuns(): Promise<TradingAgentsRunSummary[]> {
  return apiGet<TradingAgentsRunSummary[]>("/api/trading-agents/runs");
}

export async function createTradingAgentsRun(
  request: TradingAgentsCreateRunRequest,
  operatorToken: string,
): Promise<{ run_id: string }> {
  return apiPost<{ run_id: string }>("/api/trading-agents/runs", request, {
    headers: { Authorization: `Bearer ${operatorToken}` },
  });
}

export async function cancelTradingAgentsRun(
  runId: string,
  operatorToken: string,
): Promise<TradingAgentsRunMutationResponse> {
  return apiPost<TradingAgentsRunMutationResponse>(
    `/api/trading-agents/runs/${encodeURIComponent(runId)}/cancel`,
    undefined,
    { headers: { Authorization: `Bearer ${operatorToken}` } },
  );
}

export async function requeueTradingAgentsRun(
  runId: string,
  operatorToken: string,
): Promise<TradingAgentsRunMutationResponse> {
  return apiPost<TradingAgentsRunMutationResponse>(
    `/api/trading-agents/runs/${encodeURIComponent(runId)}/requeue`,
    undefined,
    { headers: { Authorization: `Bearer ${operatorToken}` } },
  );
}

export async function createTradingAgentsWatchJob(
  runId: string,
  request: TradingAgentsWatchJobRequest,
  operatorToken: string,
): Promise<TradingAgentsWatchJobResponse> {
  return apiPost<TradingAgentsWatchJobResponse>(
    `/api/trading-agents/runs/${encodeURIComponent(runId)}/watch-job`,
    request,
    { headers: { Authorization: `Bearer ${operatorToken}` } },
  );
}

export async function getTradingAgentsRun(runId: string): Promise<TradingAgentsRun> {
  return apiGet<TradingAgentsRun>(
    `/api/trading-agents/runs/${encodeURIComponent(runId)}`,
  );
}

/** 통합 Markdown 원문 다운로드 경로(게이트웨이 `/reports/:runId` → 업스트림 `/report`). */
export function tradingAgentsReportMarkdownPath(runId: string): string {
  return buildApiUrl(`/api/trading-agents/reports/${encodeURIComponent(runId)}`);
}

export function tradingAgentsReportHtmlPath(runId: string): string {
  return buildApiUrl(`/api/trading-agents/reports/${encodeURIComponent(runId)}/html`);
}

export function tradingAgentsReportDocxPath(runId: string): string {
  return buildApiUrl(`/api/trading-agents/reports/${encodeURIComponent(runId)}/docx`);
}

export function tradingAgentsStructuredReportPath(runId: string): string {
  return buildApiUrl(`/api/trading-agents/reports/${encodeURIComponent(runId)}/structured`);
}

export function tradingAgentsSectionReportDocxPath(
  runId: string,
  sectionKey: string,
): string {
  return buildApiUrl(
    `/api/trading-agents/reports/${encodeURIComponent(runId)}/sections/${encodeURIComponent(sectionKey)}/docx`,
  );
}

export function tradingAgentsAgentReportDocxPath(
  runId: string,
  agentKey: string,
): string {
  return buildApiUrl(
    `/api/trading-agents/reports/${encodeURIComponent(runId)}/agents/${encodeURIComponent(agentKey)}/docx`,
  );
}
