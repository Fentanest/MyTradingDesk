/**
 * Strategies API
 */

import { apiGet, apiPost, type ApiRequestOptions } from "./client";
import type {
  ExecuteRequest,
  ExecuteResponse,
  StrategyExecutionCostDefaults,
  StrategyGraphSummary,
  StrategyInfo,
  StrategyRiskDefaults,
  StrategyWatchBotDefaults,
  StrategyTimeframe,
} from "@/types/signal";
import type { BuilderState } from "@/types/builder";
import { movingAverageValidationErrors } from "@/lib/builder/movingAverageValidation";
import { parseYamlToBuilderState } from "@/lib/builder/yamlImporter";

export interface StrategiesListResponse {
  strategies: StrategyInfo[];
}

export interface StrategyTemplateSummary {
  id: string;
  name: string;
  description: string;
  category: string;
  tags?: string[];
  strategy_version?: number;
  builder_mode?: "algorithm_graph" | "stage_builder";
  param_group_count?: number;
  state_variable_count?: number;
  graph_summary?: StrategyGraphSummary;
  recommended_timeframe?: StrategyTimeframe;
  watchbot_defaults?: StrategyWatchBotDefaults;
  risk_defaults?: StrategyRiskDefaults;
  execution_cost_defaults?: StrategyExecutionCostDefaults;
  file?: string;
}

export interface StrategyTemplateDetail {
  id: string;
  name: string;
  yaml: string;
  strategy_version?: number;
  builder_mode?: "algorithm_graph" | "stage_builder";
  param_group_count?: number;
  state_variable_count?: number;
  graph_summary?: StrategyGraphSummary;
  recommended_timeframe?: StrategyTimeframe;
  watchbot_defaults?: StrategyWatchBotDefaults;
  risk_defaults?: StrategyRiskDefaults;
  execution_cost_defaults?: StrategyExecutionCostDefaults;
}

export interface StrategyTemplatesResponse {
  success: boolean;
  data: StrategyTemplateSummary[];
  total: number;
  templates: StrategyTemplateSummary[];
}

export interface StrategyTemplateDetailResponse {
  success: boolean;
  data: StrategyTemplateDetail;
}

export async function listStrategies(): Promise<StrategiesListResponse> {
  return apiGet<StrategiesListResponse>("/api/strategies");
}

export async function listStrategyTemplates(): Promise<StrategyTemplatesResponse> {
  return apiGet<StrategyTemplatesResponse>("/api/files/templates");
}

export async function getStrategyTemplate(
  templateId: string,
): Promise<StrategyTemplateDetailResponse> {
  return apiGet<StrategyTemplateDetailResponse>(
    `/api/files/templates/${encodeURIComponent(templateId)}`
  );
}

export async function executeStrategy(
  strategyId: string,
  stocks: string[],
  params: Record<string, number | string> = {},
  builderState?: BuilderState,
  signalTimeframe?: StrategyTimeframe,
  usDailySignalTiming?: "after_settlement" | "at_market_close",
): Promise<ExecuteResponse> {
  const validationState = builderState ?? parseYamlToBuilderState(
    (await getStrategyTemplate(strategyId)).data.yaml, params,
  ).state;
  const errors = movingAverageValidationErrors(validationState, signalTimeframe ?? "1d", params, builderState ? "builder_state" : "server_yaml");
  if (errors.length) throw new Error(errors.join("\n"));
  const request: ExecuteRequest = {
    strategy_id: strategyId,
    stocks,
    params,
    builder_state: builderState,
    signal_timeframe: signalTimeframe,
    ...(usDailySignalTiming
      ? { us_daily_signal_timing: usDailySignalTiming }
      : {}),
  };
  return apiPost<ExecuteResponse>("/api/strategies/execute", request);
}

export interface StrategyImportValidationReport {
  valid: boolean;
  errors: string[];
  warnings: string[];
  summary?: { name?: string };
}

export interface StrategyImportValidationResponse {
  status: string;
  report: StrategyImportValidationReport;
  message?: string;
}

/** Rust 정본 가져오기 검증(읽기 전용 — 저장하지 않습니다). */
export async function validateStrategyImport(
  payload: { yaml?: string; builder_state?: BuilderState },
  signal?: AbortSignal,
): Promise<StrategyImportValidationResponse> {
  const options: ApiRequestOptions | undefined = signal ? { signal } : undefined;
  return apiPost<StrategyImportValidationResponse>("/api/strategies/validate", payload, options);
}
