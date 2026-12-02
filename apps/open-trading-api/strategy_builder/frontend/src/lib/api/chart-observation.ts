/** UC-2: API observation only, never verified-no-trade or a storage proof. */
/** Same window DTO as Rust chart_observation::ObservationWindow (KR and US). */
export type ChartObservationWindow = {
  session: string; trading_date: string;
  window_start: number; window_end: number; first_trade_ts: number | null;
  api_authority_before: number;
  pagination_complete: boolean; session_start_reached: boolean;
  supply_policy_clear: boolean; parsing_ok: boolean; complete: boolean;
};
export type ChartSessionCompletion = ChartObservationWindow & {
  session: "daytime" | "premarket" | "regular" | "after";
  reached_start: number | null; reached_end: number | null;
  reason: string; request_generation: number;
  provider_as_of: null; provider_as_of_reason: "provider_asof_unknown";
  completed_at: number | null; observed_one_minute_count: number; verified_no_trade_count: 0;
};
export type ChartObservation = {
  contract: "uc2_api_observation_v1"; request_generation: number;
  api_authority_before: number; provider_as_of: null;
  provider_as_of_reason: "provider_asof_unknown"; completed_at: number;
  sessions: ChartSessionCompletion[];
};
export function decodeChartObservation(raw: unknown): ChartObservation | null {
  if (!raw || typeof raw !== "object") return null;
  const v = raw as ChartObservation;
  if (v.contract !== "uc2_api_observation_v1" || !Number.isSafeInteger(v.request_generation) ||
      !Number.isSafeInteger(v.api_authority_before) || !Number.isSafeInteger(v.completed_at) ||
      v.provider_as_of !== null || v.provider_as_of_reason !== "provider_asof_unknown" || !Array.isArray(v.sessions)) return null;
  if (!v.sessions.every(s => s && ["daytime", "premarket", "regular", "after"].includes(s.session) &&
      typeof s.trading_date === "string" && Number.isSafeInteger(s.window_start) && Number.isSafeInteger(s.window_end) &&
      s.window_end >= s.window_start && typeof s.reason === "string" && s.verified_no_trade_count === 0 &&
      [s.pagination_complete,s.session_start_reached,s.supply_policy_clear,s.parsing_ok,s.complete].every(b => typeof b === "boolean") &&
      (!s.complete || (s.pagination_complete && s.session_start_reached && s.supply_policy_clear && s.parsing_ok)))) return null;
  return v;
}

export type NativeBucketObservation = {
  contract: "uc2_native_bucket_observation_v1";
  period_minutes: number;
  request_generation: number;
  in_progress_bucket_start: number;
  socket_authority_from: number;
  last_api_bucket_start: number | null;
  completed_at: number;
  provider_as_of: null;
  provider_as_of_reason: "provider_asof_unknown";
};

export function decodeNativeBucketObservation(raw: unknown): NativeBucketObservation | null {
  if (!raw || typeof raw !== "object") return null;
  const v = raw as NativeBucketObservation;
  if (v.contract !== "uc2_native_bucket_observation_v1" ||
      !Number.isSafeInteger(v.period_minutes) || v.period_minutes <= 1 ||
      !Number.isSafeInteger(v.request_generation) || v.request_generation <= 0 ||
      !Number.isSafeInteger(v.in_progress_bucket_start) || v.in_progress_bucket_start < 0 ||
      !Number.isSafeInteger(v.socket_authority_from) || v.socket_authority_from <= v.in_progress_bucket_start ||
      (v.last_api_bucket_start !== null && (!Number.isSafeInteger(v.last_api_bucket_start) ||
        v.last_api_bucket_start < 0 || v.last_api_bucket_start >= v.socket_authority_from)) ||
      !Number.isSafeInteger(v.completed_at) || v.completed_at < 0 ||
      v.provider_as_of !== null || v.provider_as_of_reason !== "provider_asof_unknown") return null;
  return v;
}

/** Minimal, market-common UC-5 input; adapters own session IDs and wire formats. */
export type MinuteDisplayObservation = {
  api_authority_before: number;
  sessions: ChartObservationWindow[];
};
export type ProviderMinuteDisplayInput = MinuteDisplayObservation & {
  minutes: { candle: { ts: number; open: number; high: number; low: number; close: number; volume: number }; session: string; trading_date: string; finality: "final" | "forming" }[];
};

/** Display transport state, independent of UC-2 session completion. */
export type MinuteAcquisition = {
  contract: "minute_first_page_v1"; state: "partial" | "finished" | "failed" | "expired";
  acquisition_id: string; revision: number; continuation: string | null;
  request_generation: number; api_authority_before: number; deadline_ms: number;
  provider_calls_total: number; complete: boolean; pagination_complete: boolean;
  display_rows: { ts: number; open: number; high: number; low: number; close: number; volume: number }[];
};
export function decodeMinuteAcquisition(raw: unknown): MinuteAcquisition | null {
  if (raw == null) return null;
  const v = raw as MinuteAcquisition;
  if (v.contract !== "minute_first_page_v1" || !["partial","finished","failed","expired"].includes(v.state) ||
      typeof v.acquisition_id !== "string" || !v.acquisition_id ||
      ![v.revision,v.request_generation,v.api_authority_before,v.deadline_ms,v.provider_calls_total].every(Number.isSafeInteger) ||
      v.revision < 1 || !Array.isArray(v.display_rows) ||
      (v.state === "partial" ? typeof v.continuation !== "string" || !v.continuation || v.complete !== false || v.pagination_complete !== false : v.continuation !== null) ||
      !v.display_rows.every(r => r && Number.isSafeInteger(r.ts) && r.ts % 60 === 0 && r.ts < v.api_authority_before &&
        [r.open,r.high,r.low,r.close,r.volume].every(Number.isFinite) && Math.min(r.open,r.high,r.low,r.close) > 0 && r.volume >= 0 &&
        (r.volume === 0 || (r.high >= Math.max(r.open,r.close) && r.low <= Math.min(r.open,r.close))))) throw Error("분봉 응답 확인 실패");
  return v;
}
