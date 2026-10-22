/**
 * N4 비용 기본값·계좌 오버레이·실시간 projection API.
 *
 * 계산식은 Go resolver 한 곳에만 있고 이 모듈은 decimal 문자열을 그대로
 * 운반한다. 계좌번호 타입, TS 수수료 계산, 저장 뒤 Overview 재조회는 기각했다.
 */

import { screenText } from "@/lib/api/client";
import { decodePortfolioProjection, type NativeHolding, type NativeTotal, type DecimalMetric } from "./portfolio-contract";
import {
  apiDeleteWithBody,
  apiGet,
  apiPatch,
  apiPost,
  type ApiResponse,
  type ApiRequestOptions,
} from "./client";

export type PricingAccount = {
  broker: string;
  broker_label: string;
  account_ref: string;
};

export type PricingRule = {
  when?: { notional_lte: string };
  otherwise?: boolean;
  charge: { fixed?: string; notional_rate?: string };
};

export type PricingChargeFields = {
  currency: string;
  applicability_status: "charge" | "not_applicable" | string;
  notional_rate?: string | null;
  per_share?: string | null;
  fixed?: string | null;
  min?: string | null;
  max?: string | null;
  cap?: string | null;
  rules?: PricingRule[];
  calculation_unit: string;
  rounding_mode: string;
  rounding_increment: string;
  calculation_order: string[];
  effective_from: string;
  effective_to: string | null;
  source_url: string | null;
  verified_at: string | null;
  evidence_kind: "official" | "corroborated" | "user_provided" | "secondary" | string;
  resolution_status: "verified" | "user_asserted" | "unverified" | string;
  resolver_eligible: boolean;
};

export type PricingSettingsRow = {
  row_id: string;
  owner_array: "market_charges" | "broker_pricing" | "fx_pricing";
  component_id: string;
  broker?: string;
  market?: string;
  listing_board?: string;
  execution_venue?: string;
  instrument_type?: string;
  account_type?: string;
  side?: string;
  currency_pair?: string;
  default: PricingChargeFields;
  current: PricingChargeFields | null;
  editable: boolean;
  evidence_badge: string;
  calculation_badge: string;
  /** Gateway SW-P22 codes; absent from older gateways. */
  evidence_badge_code?: "official" | "corroborated" | "user_provided" | "secondary" | string;
  calculation_badge_code?: PricingCalculationBadgeCode | string;
  /** Gateway SW-P22-F3: the saved account patch for this row, or null; independent of the current value's source. Absent from older gateways. */
  user_override?: Record<string, string> | null;
};

export type PricingCalculationBadgeCode =
  | "applied" | "observed" | "unverified" | "not_applicable"
  | "fund_tax_type_unavailable" | "commission_only_tax_unavailable" | "kis_account_type_required"
  | "estimated";

export type PricingSettings = {
  schema_version: number;
  accounts: PricingAccount[];
  /** available = confirmed list (0 accounts included), partial = some accounts failed, unavailable = list not confirmed (rows still sent). Older gateways answer HTTP 503 accounts_unavailable instead. */
  accounts_status?: "available" | "partial" | "unavailable" | string;
  selected_account_ref?: string;
  pricing_profile?: { account_type: string; source: string };
  runtime_policy: {
    broker_projection_ttl_seconds: number;
    quote_stale_seconds: number;
    quote_future_skew_seconds: number;
    projection_throttle_ms: number;
  };
  pricing_revision: string;
  writes_locked: boolean;
  warnings: string[];
  rows: PricingSettingsRow[];
};

export type PortfolioProjection = {
 schema_version?: number;
 venue_axis?: string;
 account_valuations?: Array<{account_ref:string;broker:string;native_currency_totals:NativeTotal[]}>;
 holding_generation?: string;
 valuation_generation?: string;
 recalc_identity?: string;
 valuation_basis?: "strict" | "display" | string;
 next_revaluation_at?: string | null;
 next_revaluation_state?: "scheduled" | "unknown" | string;
 next_revaluation_reason?: string;
 native_currency_totals?: NativeTotal[];
  calculated_at: string;
  projection_as_of: string | null;
  pricing_revision: string;
  projections: Array<{
 account_ref?: string;
 broker?: string;
 native?: NativeHolding;
 liquidation_cost?:DecimalMetric;
 applied_venue?: string;
 missing_venue?: string;
 assumption_kind?: string;
 missing_venue_reason?: string;
    market: string;
    symbol: string;
    projection_price: string | null;
    currency: string;
    projected_after_cost_return_pct: string | null;
    status: string;
    reason?: string;
    quoted_at?: string | null;
    price_date?: string;
    source?: string;
    observed_at?: string | null;
    axis?: string;
    axis_state?: "open" | "closed" | "unknown" | string;
    prev_close?: string | null;
    prev_close_reason?: string;
    daily_close_reason?: string;
    day_change_direction?: "up" | "down" | "flat" | "unknown" | string;
    conservative_venue_assumption: boolean;
    components: Array<{
      component_id: string;
      amount: string | null;
      currency: string;
      status: string;
      source: "broker" | "overlay" | "default" | null;
    }>;
  }>;
};

export type PricingMutationResult = {
  account_ref: string;
  overrides: Array<{ row_id: string; patch: Record<string, string> }>;
  pricing_profile?: { account_type: string; source: string };
  pricing_revision: string;
  request_id: string;
  deduplicated: boolean;
};

function requireData<T>(response: ApiResponse<T>): T {
  if (response.status !== "success" || !response.data) {
    throw new Error(screenText(response.message, "비용 설정 조회 실패"));
  }
  return response.data;
}

function operatorOptions(token: string): ApiRequestOptions {
  return { headers: { Authorization: `Bearer ${token}` } };
}

export async function getPricingSettings(accountRef = "", signal?: AbortSignal): Promise<PricingSettings> {
  const query = accountRef ? `?account_ref=${encodeURIComponent(accountRef)}` : "";
  return requireData(await apiGet<ApiResponse<PricingSettings>>(`/api/portfolio/pricing/settings${query}`, { signal }));
}

export async function getPortfolioProjection(
  request: {
    account_ref?: string;
    holding_generation?: string;
    accounts?: Array<{ account_ref: string; prices: Array<{
      market: string;
      symbol: string;
      price: string;
      quoted_at: string | null;
      price_date?: string;
      source?: "feed_snapshot" | "daily_close";
      observed_at?: string | null;
      axis?: string;
      day_change_direction?: "up" | "down" | "flat" | "unknown";
    }> }>;
    axis_states?: Array<{
      market: "kr" | "us";
      axis: string;
      state: "open" | "closed" | "unknown";
      trading_date?: string;
    }>;
    venue_axis: string;
    prices?: Array<{ market: string; symbol: string; price: string; quoted_at: string }>;
    pricing_revision_seen?: string;
    valuation_basis?: "strict" | "display";
  },
  signal?: AbortSignal,
): Promise<PortfolioProjection> {
  const data = requireData(await apiPost<ApiResponse<unknown>>("/api/portfolio/projection", request, { signal }));
  const stale = portfolioProjectionStale(data);
  if (stale) throw stale;
  return decodePortfolioProjection(data);
}

/** The holding generation or pricing revision changed before/while the server
 * calculated. No rows are returned; reload the latest generation and recalculate. */
export class PortfolioProjectionStale extends Error {
  readonly stale: "holding_generation" | "pricing_revision";
  readonly holdingGeneration: string;
  constructor(stale: "holding_generation" | "pricing_revision", holdingGeneration: string) {
    super("보유 자료 또는 비용 설정이 변경되었습니다. 최신 자료로 다시 계산합니다.");
    this.stale = stale;
    this.holdingGeneration = holdingGeneration;
  }
}

export function portfolioProjectionStale(value: unknown): PortfolioProjectionStale | null {
  if (!value || typeof value !== "object" || !("stale" in value)) return null;
  const { schema_version: schema, stale, holding_generation: generation, ...rest } = value as Record<string, unknown>;
  if (schema !== 2 || (stale !== "holding_generation" && stale !== "pricing_revision") || typeof generation !== "string" || Object.keys(rest).length > 0) {
    throw new Error("projection stale response is invalid");
  }
  return new PortfolioProjectionStale(stale, generation);
}

type MutationAuth = { idempotency_key: string; challenge_id: string };

export async function patchPricingRow(token: string, accountRef: string, rowID: string, patch: Record<string, string>, auth: MutationAuth): Promise<PricingMutationResult> {
  return requireData(await apiPatch<ApiResponse<PricingMutationResult>>(
    `/api/portfolio/pricing/settings/${encodeURIComponent(accountRef)}/rows/${encodeURIComponent(rowID)}`,
    { ...auth, patch }, operatorOptions(token),
  ));
}

export async function restorePricingRow(token: string, accountRef: string, rowID: string, auth: MutationAuth): Promise<PricingMutationResult> {
  return requireData(await apiDeleteWithBody<ApiResponse<PricingMutationResult>>(
    `/api/portfolio/pricing/settings/${encodeURIComponent(accountRef)}/rows/${encodeURIComponent(rowID)}`,
    auth, operatorOptions(token),
  ));
}

export async function restoreAllPricing(token: string, accountRef: string, auth: MutationAuth): Promise<PricingMutationResult> {
  return requireData(await apiDeleteWithBody<ApiResponse<PricingMutationResult>>(
    `/api/portfolio/pricing/settings/${encodeURIComponent(accountRef)}/overrides`,
    auth, operatorOptions(token),
  ));
}

export async function patchPricingProfile(token: string, accountRef: string, accountType: string, auth: MutationAuth): Promise<PricingMutationResult> {
  return requireData(await apiPatch<ApiResponse<PricingMutationResult>>(
    `/api/portfolio/pricing/settings/${encodeURIComponent(accountRef)}/profile`,
    { ...auth, pricing_profile: { account_type: accountType, source: "user_asserted" } }, operatorOptions(token),
  ));
}
