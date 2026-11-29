/**
 * Phase-3 system status and operator-control client.
 *
 * AUTH-04: operator calls are authorized by the WTS login session cookie
 * (HttpOnly, browser-managed). No bearer value is accepted, stored, or sent;
 * every mutation still binds a one-time server challenge.
 */

import { ApiError, apiGet, apiPost, koreanOnlyText } from "./client";
import { assertWebSessionGeneration, webSessionGeneration } from "./web-session";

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

export type SystemSocketReservations = {
  state: string;
  message?: string;
  last_observed?: { observed_at: string; occupied: number; limit: number; complete: boolean };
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
    ws_sessions?: SystemSocketReservations;
    sockets: Array<{
      id: number;
      market: "kr" | "us" | "mixed" | string;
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
    et_day_calls?: number | null;
    rolling_24h_calls?: number | null;
    rate_limit_detected_at?: string | null;
    estimated_remaining?: number | null;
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

export async function collectOfficialCalendarNow(key: string): Promise<OfficialCalendarResult> {
  const generation = webSessionGeneration();
  const issued = await issueOperatorChallenge({
    operation_class: "official_calendar_collect",
    scope: { request_id: "official-calendar" },
    idempotency_key: key,
  });
  // 챌린지를 받는 동안 세션이 바뀌었으면 실행 단계를 보내지 않는다(재로그인 뒤 남은 챌린지 자동 제출 금지).
  assertWebSessionGeneration(generation);
  return apiPost<OfficialCalendarResult>(
    "/api/system/ops/official-calendar/collect",
    { idempotency_key: key, challenge_id: issued.challenge_id },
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

/**
 * 운영 요청 오류의 화면 문구. 원문 응답·내부 코드(「[code / category]」)·영문 서버 문구는 내지 않는다
 * (SW-P16-F1). 서버가 준 한국어 안내 문장만 그대로 쓰고, 그 밖에는 HTTP 상태로 사용자 문구를 고른다.
 */
function koreanMessage(value: string | undefined): string | null {
  const text = value?.trim();
  return koreanOnlyText(text);
}

function operatorStatusMessage(statusCode: number): string {
  if (statusCode === 401 || statusCode === 403) return "관리자 인증 실패";
  if (statusCode === 409) return "현재 상태에서는 실행할 수 없습니다.";
  if (statusCode === 429) return "요청이 많습니다. 잠시 후 다시 시도해 주세요.";
  if (statusCode >= 500) return "서버가 요청을 처리하지 못했습니다.";
  return "요청이 거부되었습니다.";
}

export function formatOperatorError(cause: unknown): string {
  if (!(cause instanceof ApiError)) {
    if (cause instanceof TypeError) return "서버에 연결하지 못했습니다.";
    // 화면 쪽에서 만든 한국어 검증 문구(예: 비용 설정 입력 오류)는 그대로 보여 준다.
    return (cause instanceof Error ? koreanMessage(cause.message) : null) ?? "요청을 완료하지 못했습니다.";
  }
  const nested = operatorErrorDTO(cause.payload?.error);
  const flattened = operatorErrorDTO(cause.payload);
  const dto = nested ?? flattened;
  const message = koreanMessage(dto?.message) ?? koreanMessage(cause.payload?.message) ?? operatorStatusMessage(cause.statusCode);
  const resumable = dto?.resumable === undefined ? "" : dto.resumable ? " · 재개 가능" : " · 재개 불가";
  return `${message}${resumable}`;
}

export function getSystemStatus(signal?: AbortSignal): Promise<SystemStatus> {
  return apiGet<SystemStatus>("/api/system/status", { signal });
}

export function issueOperatorChallenge(binding: OperatorBinding): Promise<OperatorChallenge> {
  return apiPost<OperatorChallenge>("/api/system/ops/challenges", binding);
}

export function validateCredentialNow(
  credentialID: string,
  idempotencyKey: string,
  challengeID: string,
): Promise<OperatorResult> {
  return apiPost<OperatorResult>(
    `/api/system/ops/credentials/${encodeURIComponent(credentialID)}/validate`,
    { idempotency_key: idempotencyKey, challenge_id: challengeID },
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
