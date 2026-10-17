/**
 * Phase-3 system status and operator-control client.
 *
 * Operator bearer values are accepted only as call arguments. Keeping them in
 * module state, localStorage, sessionStorage, URLs, or error messages was
 * rejected; the page owns an in-memory React state for the current mount only.
 */

import { ApiError, apiGet, apiPost, type ApiRequestOptions } from "./client";

export type SystemProbe = {
  name: string;
  status: string;
  http_status?: number;
  checked_at: string;
};

export type SystemCredential = {
  id: string;
  owner: string;
  credential_kind: string;
  configured: boolean;
  masked_value: string;
  last_operation_class: string;
  last_result_class: string;
  last_observed_at: string;
  last_success_at: string;
  last_failure_at: string;
};

export type OperatorScope = {
  all?: boolean;
  asset?: string;
  symbol?: string;
  request_id?: string;
};

export type SystemStatus = {
  official_calendar?: OfficialCalendarStatus;
  gateway?: {
    retired_routes?: {
      mode: "register" | "observe";
      observe_since?: string;
      boot_seq?: number;
      observe_degraded: boolean;
      durable_write_error: boolean;
      groups: Record<string, {
        calls: number;
        last_call_at?: string;
        keys: number;
        previous_boots_calls?: number;
        previous_boots_last_call_at?: string;
        previous_boots_keys?: number;
      }>;
    };
  };
  schema_version: number;
  status: string;
  checked_at: string;
  config_loaded: boolean;
  cache: { hit: boolean; ttl_seconds: number };
  readiness: { status: string; dependencies: SystemProbe[] };
  services: SystemProbe[];
  /** Integer microseconds, rolling in-memory samples; null means no observation. */
  watch_bot_cycles?: {
    active_jobs: number | null;
    logical_cycle_total: CycleDurationSummary;
    evaluation_attempt_total: CycleDurationSummary;
  };
  market_feed?: {
    status: string;
    checked_at: string;
    total_sockets?: number;
    connected_sockets?: number;
    subscribed?: number;
    recent_errors?: number;
    feed_mode?: string;
    session?: string;
    sockets: Array<{
      id: number;
      market: "kr" | "us" | "mixed" | "investor" | string;
      status: string;
      connected: boolean;
      subscribed: number;
      total: number;
      last_tick_at?: string;
      last_tick_at_unix_ms?: number;
      reconnects: number;
      publish_errors: number;
    }>;
  };
  data_sources?: Array<{ key: string; label: string; impact: string }>;
  api_usage: Array<{
    id: string;
    status: string;
    classification: "authoritative" | "estimated" | "unsupported" | string;
    description: string;
    et_day_calls?: number;
    rolling_24h_calls?: number;
    rate_limit_detected_at?: string | null;
    estimated_remaining?: number;
    authoritative: boolean;
  }>;
  credentials: SystemCredential[];
};

export type CycleDurationSummary = {
  count: number | null;
  total_us: number | null;
  p50_us: number | null;
  p95_us: number | null;
};

export type OperatorBinding = {
  operation_class: string;
  scope: OperatorScope;
  idempotency_key: string;
};

export type OperatorChallenge = {
  challenge_id: string;
  expires_at: string;
  ttl_seconds: number;
};

export type OperatorResult = {
  request_id: string;
  deduplicated: boolean;
  result_class?: string;
  operation?: string;
  affected?: number;
  request_ids?: string[];
  state_authority?: string;
  credential_id?: string;
  checked_at?: string;
};

export type OfficialCalendarStatus = {
  running: boolean;
  status?: string;
  last_attempt?: string | null;
  last_success?: string | null;
  sources?: Record<string, {
    state: string;
    venue?: string;
    last_attempt?: string | null;
    last_success?: string | null;
    error?: string;
  }>;
};

export type OfficialCalendarResult = OperatorResult & {
  official_calendar: OfficialCalendarStatus;
};

export async function collectOfficialCalendarNow(token: string, key: string): Promise<OfficialCalendarResult> {
  const issued = await issueOperatorChallenge(token, {
    operation_class: "official_calendar_collect",
    scope: { request_id: "official-calendar" },
    idempotency_key: key,
  });
  return apiPost<OfficialCalendarResult>(
    "/api/system/ops/official-calendar/collect",
    { idempotency_key: key, challenge_id: issued.challenge_id },
    operatorOptions(token),
  );
}

type OperatorErrorDTO = {
  code?: string;
  category?: string;
  message?: string;
  resumable?: boolean;
};

function operatorErrorDTO(value: unknown): OperatorErrorDTO | null {
  if (!value || typeof value !== "object" || Array.isArray(value)) return null;
  const record = value as Record<string, unknown>;
  return {
    code: typeof record.code === "string" ? record.code : undefined,
    category: typeof record.category === "string" ? record.category : undefined,
    message: typeof record.message === "string" ? record.message : undefined,
    resumable: typeof record.resumable === "boolean" ? record.resumable : undefined,
  };
}

/** Render only the reviewed E-CTL error DTO fields; never echo a raw response. */
export function formatOperatorError(cause: unknown): string {
  if (!(cause instanceof ApiError)) {
    return cause instanceof Error ? cause.message : "요청을 완료하지 못했습니다.";
  }
  const nested = operatorErrorDTO(cause.payload?.error);
  const flattened = operatorErrorDTO(cause.payload);
  const dto = nested ?? flattened;
  if (!dto || (!dto.code && !dto.category && !dto.message)) {
    return cause.payload?.message || `운영 요청 실패 (HTTP ${cause.statusCode})`;
  }
  const coordinates = [dto.code, dto.category].filter(Boolean).join(" / ");
  return [
    coordinates ? `[${coordinates}]` : "",
    dto.message || "E-CTL 요청을 완료하지 못했습니다.",
    dto.resumable === undefined ? "" : dto.resumable ? "· 재개 가능" : "· 재개 불가",
  ].filter(Boolean).join(" ");
}

function operatorOptions(token: string): ApiRequestOptions {
  return { headers: { Authorization: `Bearer ${token}` } };
}

export function getSystemStatus(signal?: AbortSignal): Promise<SystemStatus> {
  return apiGet<SystemStatus>("/api/system/status", { signal });
}

export function issueOperatorChallenge(
  token: string,
  binding: OperatorBinding,
): Promise<OperatorChallenge> {
  return apiPost<OperatorChallenge>(
    "/api/system/ops/challenges",
    binding,
    operatorOptions(token),
  );
}

export function validateCredentialNow(
  token: string,
  credentialID: string,
  idempotencyKey: string,
  challengeID: string,
): Promise<OperatorResult> {
  return apiPost<OperatorResult>(
    `/api/system/ops/credentials/${encodeURIComponent(credentialID)}/validate`,
    { idempotency_key: idempotencyKey, challenge_id: challengeID },
    operatorOptions(token),
  );
}

export function manualCredentialTarget(id: string): string | null {
  switch (id) {
    case "kis:prod": return "kis";
    case "ls:prod": return "ls";
    case "toss:prod": return "toss";
    case "finnhub":
    case "opendart-context":
    case "sec-client-identity":
    case "alpha-vantage":
    case "opendart-tradingagents":
      return id;
    default:
      return null;
  }
}
