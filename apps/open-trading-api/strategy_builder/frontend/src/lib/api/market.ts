import { readMinuteHistory } from "./minute-control";
import { apiGetIntraday, type IntradayCarrier } from "./intraday-http";
/**
 * Market API
 */

import { ApiError, apiGet, buildApiUrl, type ApiRequestOptions } from "./client";
import { decodeTodayMinute, type TodayMinuteResponse } from "./today-minute";
import { decodeAftermarketSupport, type AftermarketSupport } from "./aftermarket-support";
import { decodePersistenceCoverage, type PersistenceCoverage } from "./n7s9-lrh";
import type { KrDeskSession } from "./session-authority";
import { krAnswerIdentity, krGatewayStockCode, krInDateSpan } from "@/components/markets/shared/desk/live/kr-daily-display";
export async function getTodayMinuteCandles(stockCode: string, market: "J" | "NX" | "UN", options?: ApiRequestOptions): Promise<TodayMinuteResponse> {
  const query = new URLSearchParams({market, period: "3m", window: "today"});
  return decodeTodayMinute(await apiGetIntraday<unknown>(`/api/markets/realtime/minute-candles/${stockCode}?${query}`, options), stockCode, market);
}

export interface OrderbookData {
  stock_code: string;
  stock_name: string;
  current_price: number;
  ask_prices: number[];
  ask_volumes: number[];
  bid_prices: number[];
  bid_volumes: number[];
  total_ask_volume: number;
  total_bid_volume: number;
  expected_price: number;
  expected_volume: number;
}

export interface OrderbookResponse {
  status: "success" | "error";
  data?: OrderbookData;
  message?: string;
}

function apiGetWithQuery<T>(path: string, params: URLSearchParams, options?: ApiRequestOptions): Promise<T> {
  const query = params.toString();
  return apiGet<T>(`${path}${query ? `?${query}` : ""}`, options);
}

function getDomesticStockQuote<T>(resource: "orderbook" | "investor-flow", stockCode: string, query: { mode?: string; market?: SessionQuoteMarket; scope?: string }, options?: ApiRequestOptions): Promise<T> {
  const params = new URLSearchParams();
  if (query.mode) params.set("mode", query.mode);
  if (query.market) params.set("market", query.market);
  if (query.scope) params.set("scope", query.scope);
  return apiGetWithQuery<T>(`/api/domestic-stock/quote/${resource}/${stockCode}`, params, options);
}

export interface PriceData {
  market?: SessionQuoteMarket | string;
  price: number;
  change: number;
  change_rate: number;
  open?: number;
  high: number;
  low: number;
  volume: number;
  /** null = 미제공(LS 피드 경로) */
  turnover?: number | null;
  previous_close?: number;
  stock_code?: string;
  stock_name?: string;
  w52_high: number | null;
  w52_low: number | null;
  market_cap?: number;
  foreign_ownership?: number;
  per?: number;
  pbr?: number;
  eps?: number;
  bps?: number;
  credit_ratio?: number;
  // 체결강도(LS chdegree). 게이트웨이 LS-first /quote/price 가 md:last 에 값이 있을
  // 때만 싣는다 — 없으면 "정보 없음"과 실제 값(0 근처 포함)을 구분해야 하므로 optional.
  strength?: number;
  // LS 응답이면 "ls-redis". 미설정은 다른 원천 폴백이 아니라 unavailable이다.
  source?: string;
  /** t1102/t3320/t1926 세 원천이 모두 비었을 때 true. */
  fundamentals_unavailable?: boolean;
  fundamentals_unavailable_reason?: string;
  /** 일부 TR만 실패한 경우 성공 필드는 표시하되 이 값으로 부분 상태를 고지한다. */
  fundamentals_partial?: boolean;
}

export interface PriceResponse {
  status: "success" | "error";
  data?: PriceData;
  message?: string;
}

export type SessionQuoteMarket = KrDeskSession;

export interface SessionQuoteKisOutput {
  rprs_mrkt_kor_name?: string;
  stck_prpr: string;
  prdy_vrss: string;
  prdy_ctrt: string;
  acml_tr_pbmn: string;
  acml_vol: string;
  stck_prdy_clpr: string;
  stck_oprc: string;
  stck_hgpr: string;
  stck_lwpr: string;
}

export interface SessionQuoteKisResponse {
  rt_cd?: string;
  msg_cd?: string;
  msg1?: string;
  output?: SessionQuoteKisOutput;
}

export interface InvestorFlowItem {
  label: string;
  netBuy: number | null;
  netQty?: number | null;
  unavailable_reason?: string;
  buyQty?: number;
  sellQty?: number;
  buyAmount?: number;
  sellAmount?: number;
  share?: number;
}

export interface InvestorFlowHistoryItem {
  date: string;
  close: number;
  /** null = 원천 값 없음(G1) */
  change: number | null;
  changePct: number | null;
  volume: number;
  turnover: number;
  flows: InvestorFlowItem[];
}

export interface InvestorFlowIntradayEstimateSlot {
  slot: string;
  label: string;
  foreignNetQty: number | null;
  institutionNetQty: number | null;
  combinedNetQty: number | null;
}

export interface InvestorFlowIntradayEstimate {
  available: boolean;
  note?: string;
  error?: string;
  stale?: boolean;
  stale_reason?: string;
  slots: InvestorFlowIntradayEstimateSlot[];
}

export interface ForeignTimeTrendPoint {
  time: string;
  label: string;
  current_price: number | null;
  change: number | null;
  change_pct: number | null;
  volume: number | null;
  foreign_sell_volume: number | null;
  foreign_buy_volume: number | null;
  global_net_buy_qty: number | null;
  foreign_net_buy_qty_delta: number | null;
}

export interface MemberSnapshotPartyView {
  code: string;
  name: string;
  qty: number;
  ratio?: number | null;
  foreign: boolean;
}

export interface MemberSnapshotViewData {
  foreign_net_qty: number | null;
  foreign_total_buy_qty: number | null;
  foreign_total_sell_qty: number | null;
  foreign_buy_ratio?: number | null;
  foreign_sell_ratio?: number | null;
  basis_date?: string;
  buyers: MemberSnapshotPartyView[];
  sellers: MemberSnapshotPartyView[];
}

export interface InvestorFlowData {
  code: string;
  market: string;
  scope?: string;
  scope_label?: string;
  basis_date: string;
  realtime: boolean;
  flows: InvestorFlowItem[];
  history?: InvestorFlowHistoryItem[];
  intraday_estimate?: InvestorFlowIntradayEstimate | null;
  foreign_time_trend?: ForeignTimeTrendPoint[] | null;
  foreign_time_trend_status?: "unsupported" | "unavailable" | "live" | string;
  member_snapshot?: MemberSnapshotViewData | null;
  note?: string;
  stale?: boolean;
  stale_reason?: string;
}

export interface InvestorFlowResponse {
  status: "success" | "error";
  data?: InvestorFlowData;
  message?: string;
}

export type InvestorAggregateDeskScope = "KOSPI" | "KOSDAQ" | "KOSPI200";
export type InvestorAggregateDeskMetric = "qty" | "amount";
export type InvestorAggregateDeskDirection = "buy" | "sell";

/** 응답에 없는 값은 null(화면 「—」) — 0 과 구분한다(SW-P16-F3). */
export interface InvestorAggregateDesk0440Row {
  rank: number;
  code: string;
  name: string;
  current_price: number | null;
  change: number | null;
  change_pct: number | null;
  volume: number | null;
  net_value: number | null;
  foreign_value: number | null;
  institution_value: number | null;
  investment_trust_value: number | null;
  bank_value: number | null;
  insurance_other_finance_value: number | null;
  pension_value: number | null;
  national_local_value: number | null;
  other_value: number | null;
}

export interface InvestorAggregateDesk0440Section {
  available: boolean;
  unsupported?: boolean;
  label: string;
  scope: InvestorAggregateDeskScope | string;
  scope_label: string;
  metric: InvestorAggregateDeskMetric | string;
  metric_label: string;
  unit_label: string;
  direction: InvestorAggregateDeskDirection | string;
  direction_label: string;
  rows: InvestorAggregateDesk0440Row[];
  row_count: number;
  primary_value_key?: string;
  /** W1 정본 이후 공식 KIS 0440 가집계. */
  source?: string;
  /** 과거 응답 호환 필드. 공식 장중 가집계에는 비어 있다. */
  basis_date?: string;
  note?: string;
  error?: string;
}

export interface InvestorAggregateDesk0441Row {
  rank: number;
  code: string;
  name: string;
  sell_qty: number | null;
  buy_qty: number | null;
  net_qty: number | null;
  /** 기관계 순매수 대금(원). 금액 보기(metric=amount)에서 쓴다. 구버전 응답에는 없다. */
  net_amount?: number | null;
  volume: number | null;
  current_price: number | null;
  change: number | null;
  change_pct: number | null;
}

export interface InvestorAggregateDesk0441Table {
  label: string;
  direction: InvestorAggregateDeskDirection | string;
  /** 이 표의 조회 성공 여부 — 매수·매도 한쪽만 실패할 수 있다. 구버전 응답에는 없다. */
  available?: boolean;
  rows: InvestorAggregateDesk0441Row[] | null;
  row_count: number;
  error?: string;
}

export interface InvestorAggregateDesk0441Section {
  available: boolean;
  unsupported?: boolean;
  label: string;
  scope: InvestorAggregateDeskScope | string;
  scope_label: string;
  /** 0441 표의 기준 — 화면 수량/금액 전환을 따른다. 구버전 응답에는 없다(수량). */
  metric?: InvestorAggregateDeskMetric | string;
  unit_label: string;
  absolute_values_available?: boolean;
  absolute_values_unsupported?: boolean;
  absolute_values_unsupported_reason?: "gross_buy_sell_not_in_official_response" | string;
  absolute_values_after_cutoff?: boolean;
  absolute_values_basis_date?: string;
  sell_top: InvestorAggregateDesk0441Table;
  buy_top: InvestorAggregateDesk0441Table;
  note?: string;
  error?: string;
}

export interface InvestorAggregateDeskData {
  scope: InvestorAggregateDeskScope | string;
  scope_label: string;
  metric: InvestorAggregateDeskMetric | string;
  metric_label: string;
  direction: InvestorAggregateDeskDirection | string;
  direction_label: string;
  fetched_at: string;
  hts_0440: InvestorAggregateDesk0440Section;
  hts_0441: InvestorAggregateDesk0441Section;
  note?: string;
  supports_kospi200?: boolean;
  stale?: boolean;
  stale_reason?: string;
}

export interface InvestorAggregateDeskResponse {
  status: "success" | "error";
  data?: InvestorAggregateDeskData;
  message?: string;
}

// ── 시장 전체 시간대별 투자자 매매추이 ──────────────────────────────────
// KRX 코스피/코스닥 당일 금액 — 한투 0403 의 1분 영속 스냅샷(백만원) 하나다.
// NXT·통합 축은 한투 공식에 없어 제공하지 않는다.
/** 한투 응답의 빈 값은 null(0 으로 확정하지 않음). */
export interface InvestorTimeTrendInvestors {
  individual: number | null;
  foreign_total: number | null;
  institution_total: number | null;
  securities: number | null;
  invest_trust: number | null;
  private_fund: number | null;
  bank: number | null;
  insurance: number | null;
  merchant_bank: number | null;
  pension_fund: number | null;
  other_corp: number | null;
  state_org: number | null;
}

export interface InvestorTimeTrendRow {
  /** 소스 시각(HHMMSS[00]); KIS 0403 기록은 Gateway KST 분시각 */
  time: string;
  /** HH:MM */
  label: string;
  investors: InvestorTimeTrendInvestors;
}

export interface InvestorTimeTrendData {
  available?: boolean;
  source?: "kis" | string;
  tr?: string;
  market: string;
  exchange: string;
  /** value(금액 — 실측 백만원) | volume(수량) */
  unit: string;
  unit_label: string;
  day: string;
  mode: string;
  count: number;
  truncated: boolean;
  summary: InvestorTimeTrendInvestors;
  rows: InvestorTimeTrendRow[];
  stale?: boolean;
  stale_reason?: string;
  unavailable_reason?: string;
}

export interface InvestorTimeTrendResponse {
  status: "success" | "error";
  data?: InvestorTimeTrendData;
  message?: string;
}

/**
 * 시장 전체 시간대별 투자자 순매수(KRX 당일 누적·금액). 게이트웨이가 60초 캐시를
 * 두므로 호출측 폴링은 60초 이상으로 유지한다.
 */
export async function getInvestorTimeTrend(
  market: "kospi" | "kosdaq" = "kospi",
  options?: ApiRequestOptions,
): Promise<InvestorTimeTrendResponse> {
  return apiGet<InvestorTimeTrendResponse>(
    `/api/markets/investor-time-trend?market=${market}`,
    options,
  );
}

// ── 시장 전체 일별 투자자 매매추이(KIS 0404) ─────────────────────────
export type InvestorDailyTrendInvestors = {
  [Field in keyof InvestorTimeTrendInvestors]: number | null;
};

export interface InvestorDailyTrendRow {
  /** 실제 원천 응답 거래일(YYYYMMDD). */
  date: string;
  index_value: number | null;
  volume: InvestorDailyTrendInvestors;
  amount: InvestorDailyTrendInvestors;
}

export interface InvestorDailyTrendData {
  source: "kis" | string;
  tr: "FHPTJ04040000" | string;
  market: string;
  exchange: string | null;
  period: "D" | string;
  count: number;
  rows: InvestorDailyTrendRow[];
  stale?: boolean;
  stale_reason?: string;
  unavailable_reason?: string;
}

export interface InvestorDailyTrendResponse {
  status: "success" | "error";
  data?: InvestorDailyTrendData;
  message?: string;
}

/**
 * KIS 0404 일별 자료. 카드 기준일은 이 응답의 최신
 * `rows[].date`이며 클라이언트의 오늘 날짜를 대신 붙이지 않는다.
 */
export async function getInvestorDailyTrend(
  market: "kospi" | "kosdaq" | "kospi200" = "kospi",
  exchange: "K" | "N" | "U" = "K",
): Promise<InvestorDailyTrendResponse> {
  return apiGet<InvestorDailyTrendResponse>(
    `/api/markets/investor-daily-trend?market=${market}&exchange=${exchange}`,
  );
}

export interface CommunityPost {
  id?: string;
  title: string;
  author?: string;
  topic?: string;
  written_at?: string;
  url?: string;
  excerpt?: string;
  like_count?: number;
  reply_count?: number;
  read_count?: number;
  holding_status?: string;
  trade_context?: string[];
  image_urls?: string[];
}

export interface CommunitySource {
  source: string;
  source_label: string;
  status: "ok" | "empty" | "unavailable";
  note?: string;
  posts: CommunityPost[];
}

export interface DailyChartKisItem {
  stck_bsop_date: string;
  stck_oprc: string;
  stck_hgpr: string;
  stck_lwpr: string;
  stck_clpr: string;
  acml_vol: string;
}

export interface DailyChartKisResponse {
  rt_cd?: string;
  msg_cd?: string;
  msg1?: string;
  output2?: DailyChartKisItem[];
}

export async function getOrderbook(stockCode: string, mode?: string, market?: SessionQuoteMarket, options?: ApiRequestOptions): Promise<OrderbookResponse> {
  return getDomesticStockQuote<OrderbookResponse>("orderbook", stockCode, { mode, market }, options);
}

/**
 * 현재가 단건. `market`(J/NX/UN)은 **반드시 활성 세션을 넘길 것** — 게이트웨이가
 * 그 축으로 LS 버스를 고른다. 예전엔 이 파라미터가
 * 아예 없어 서버가 J 로 고정 조회했고, 그래서 통합 탭 hero 에 정규장 거래량이
 * 떴다(같은 화면에서 타일 거래량과 두 값 공존 — CLAUDE.md 11 위반).
 */
export async function getCurrentPrice(
  stockCode: string,
  mode?: string,
  market?: SessionQuoteMarket,
  options?: ApiRequestOptions,
): Promise<PriceResponse> {
  const params = new URLSearchParams();
  if (mode) params.set("mode", mode);
  if (market) params.set("market", market);
  const query = params.toString();
  return apiGet<PriceResponse>(
    `/api/domestic-stock/quote/price/${stockCode}${query ? `?${query}` : ""}`,
    options,
  );
}

// LS realtime bus (Redis) — domestic live price source after the LS cutover.
export interface LsRealtimeQuote {
  /** Original LS local clock/session proof, also present on the Go Quote DTO. */
  tz?: string;
  date?: string;
  /** US GSC's original KST pair; used only to prove absolute trade time. */
  kor_date?: string;
  kor_time?: string;
  session_code?: string;
  code: string;
  market: string;
  feed_mode?: "krx" | "nxt" | "unified" | string;
  price: number;
  change?: number;
  change_pct: number;
  trade_volume: number;
  acc_volume: number;
  turnover?: number;
  open: number;
  high: number;
  low: number;
  trade_time?: string;
  /** Explicit producer price convention, when a future feed publishes one. */
  price_basis?: string;
  session: string;
  recv_ts: number;
  present: boolean;
  // 체결강도(LS 체결 프레임 chdegree). 피드가 프레임에서 못 뽑은 코드는 필드 자체가
  // 빠지므로 optional — 소비자는 "정보 없음"과 실측값을 구분할 수 있다.
  strength?: number;
}

export interface LsRealtimePricesResponse {
  source: string;
  quotes: LsRealtimeQuote[];
}

export type LastKnownPriceAxis =
  | "krx"
  | "nxt"
  | "unified"
  | "daytime"
  | "premarket"
  | "regular"
  | "after";

/**
 * 보조 관측(현재는 미장 정규장 종가 옆 애프터마켓 마지막 값). 표시 전용이며
 * 주문·평가·차트 입력이 아니다. `status !== "observed"` 면 값은 null 이고
 * 화면은 값을 지어내지 않고 `-` 로 표기한다.
 */
export type LastKnownSecondaryObservation = {
  session: LastKnownPriceAxis;
  price: number | null;
  price_date?: string;
  quoted_at: string | null;
  source?: string;
  status: "observed" | "absent" | "stale";
};

/**
 * `include_stale=true`의 표시 전용 계약. 이 객체는 주문·차트 틱이 아니라
 * 데스크 현재가 readout을 콜드 부트스트랩하는 데만 사용한다.
 */
export type LastKnownPriceQuote = {
  reference_trading_date?: string;
  requested_axis?: string;
  requested_axis_open?: boolean|null;
  requested_axis_date?: string;
  requested_axis_start_at?: string;
  requested_axis_incomplete?: boolean;
  requested_axis_end_at?: string;
  requested_axis_fallback_before?: string;
  poll_interval_ms?: number;
  cache_observed_at?: string | null;
  /** Original bar interval, distinct from a native trade timestamp. */
  basis_start?: string | null;
  basis_end?: string | null;
  basis_session?: string;
  kind: "live_tick" | "snapshot";
  market: "kr" | "us";
  symbol: string;
  quote_axis: LastKnownPriceAxis;
  price: number | null;
  source: string;
  price_date: string;
  quoted_at: string | null;
  observed_at: string | null;
  stale_reason: string;
  /** 이 종목의 시세 조회 자체가 실패했는지. 종목별 판정에 쓴다. */
  query_failed?: boolean;
  daily_close_reason?: string;
  durable_at: string | null;
  /** Change belongs to this observation's trading date, never the request date. */
  change?: number;
  change_pct?: number;
  previous_close?: number;
  previous_close_date?: string;
  strength?: number;
  open?: number;
  high?: number;
  low?: number;
  volume?: number;
  /** 표시 전용 보조 관측. 서버가 없으면 필드 자체가 없다. */
  secondary_observation?: LastKnownSecondaryObservation;
};

export type LastKnownPricesResponse = {
  query_failed?: boolean;
  /** 클라이언트 표식: 이 응답은 stored_only=true 요청(저장값 복원)의 것이다. 정식 조회 결과가 아니다. */
  stored_only?: true;
  /** 클라이언트 표식: 이 응답을 만든 요청의 대상 종목(성공·실패 판정 범위). */
  requested_codes?: string[];
  status?: "success" | "error";
  source: string;
  market: "kr" | "us";
  quote_axis: LastKnownPriceAxis;
  quotes: LastKnownPriceQuote[];
};

function lastKnownTimestamp(value: unknown): value is string | null {
  return value === null ||
    (typeof value === "string" && value.length > 0 && Number.isFinite(Date.parse(value)));
}

function lastKnownDate(value: unknown): value is string {
  return typeof value === "string" && (value === "" || /^\d{4}-\d{2}-\d{2}$/.test(value));
}

function lastKnownAxis(value: unknown): value is LastKnownPriceAxis {
  return value === "krx" || value === "nxt" || value === "unified" ||
    value === "daytime" || value === "premarket" || value === "regular" || value === "after";
}

/** 보조 관측 계약 — observed 는 값·시각·거래일이 모두 있어야 하고,
 * absent/stale 은 값을 실으면 안 된다(값 지어내기 금지). */
function lastKnownSecondaryObservation(value: unknown): value is LastKnownSecondaryObservation {
  if (!value || typeof value !== "object" || Array.isArray(value)) return false;
  const raw = value as Record<string, unknown>;
  if (!lastKnownAxis(raw.session)) return false;
  if (raw.status !== "observed" && raw.status !== "absent" && raw.status !== "stale") return false;
  if (raw.source !== undefined && typeof raw.source !== "string") return false;
  if (raw.price_date !== undefined && (typeof raw.price_date !== "string" || !/^\d{4}-\d{2}-\d{2}$/.test(raw.price_date) ||
    !Number.isFinite(Date.parse(raw.price_date + "T00:00:00Z")) ||
    new Date(raw.price_date + "T00:00:00Z").toISOString().slice(0, 10) !== raw.price_date)) return false;
  if (raw.status === "observed") {
    return typeof raw.price === "number" && Number.isFinite(raw.price) && raw.price > 0 &&
      typeof raw.quoted_at === "string" && raw.quoted_at.length > 0 && Number.isFinite(Date.parse(raw.quoted_at)) &&
      raw.price_date !== undefined;
  }
  return raw.price === null && raw.quoted_at === null;
}

export function decodeLastKnownPrices(value: unknown): LastKnownPricesResponse {
  if (!value || typeof value !== "object" || Array.isArray(value)) {
    throw new Error("마지막 체결 응답이 객체가 아닙니다");
  }
  const raw = value as Record<string, unknown>;
  if (
    typeof raw.source !== "string" ||
    (raw.market !== "kr" && raw.market !== "us") ||
    !lastKnownAxis(raw.quote_axis) ||
    !Array.isArray(raw.quotes)
  ) {
    throw new Error("마지막 체결 응답 헤더가 손상되었습니다");
  }
  const quotes = raw.quotes.map((item, index): LastKnownPriceQuote => {
    if (!item || typeof item !== "object" || Array.isArray(item)) {
      throw new Error(`마지막 체결 응답 ${index}번 항목이 손상되었습니다`);
    }
    const quote = item as Record<string, unknown>;
    if (
      (quote.kind !== "live_tick" && quote.kind !== "snapshot") ||
      (quote.market !== "kr" && quote.market !== "us") ||
      typeof quote.symbol !== "string" || quote.symbol.length === 0 ||
      !lastKnownAxis(quote.quote_axis) ||
      !(quote.price === null || (typeof quote.price === "number" && Number.isFinite(quote.price) && quote.price > 0)) ||
      typeof quote.source !== "string" || quote.source.length === 0 ||
      !lastKnownDate(quote.price_date) ||
      !lastKnownTimestamp(quote.quoted_at) ||
      !lastKnownTimestamp(quote.observed_at) ||
      typeof quote.stale_reason !== "string" ||
      (quote.query_failed !== undefined && typeof quote.query_failed !== "boolean") ||
      (quote.daily_close_reason !== undefined && typeof quote.daily_close_reason !== "string") ||
      !lastKnownTimestamp(quote.durable_at) ||
      (quote.reference_trading_date !== undefined && typeof quote.reference_trading_date!=="string") ||
      (quote.requested_axis_date !== undefined && typeof quote.requested_axis_date!=="string") ||
      (quote.requested_axis !== undefined && typeof quote.requested_axis!=="string") ||
      (quote.requested_axis_open != null && typeof quote.requested_axis_open!=="boolean") ||
      (quote.requested_axis_start_at !== undefined && !lastKnownTimestamp(quote.requested_axis_start_at)) ||
      (quote.requested_axis_incomplete !== undefined && typeof quote.requested_axis_incomplete!=="boolean") ||
      (quote.requested_axis_end_at !== undefined && !lastKnownTimestamp(quote.requested_axis_end_at)) ||
      (quote.requested_axis_fallback_before !== undefined && !lastKnownTimestamp(quote.requested_axis_fallback_before)) ||
      (quote.poll_interval_ms !== undefined && (typeof quote.poll_interval_ms!=="number" || !Number.isFinite(quote.poll_interval_ms) || quote.poll_interval_ms<0)) ||
      (quote.cache_observed_at !== undefined && !lastKnownTimestamp(quote.cache_observed_at)) ||
      (quote.basis_start !== undefined && !lastKnownTimestamp(quote.basis_start)) ||
      (quote.basis_end !== undefined && !lastKnownTimestamp(quote.basis_end)) ||
      (quote.basis_session !== undefined && typeof quote.basis_session !== "string") ||
      (quote.secondary_observation !== undefined && !lastKnownSecondaryObservation(quote.secondary_observation))
    ) {
      throw new Error(`마지막 체결 응답 ${index}번 항목의 11필드 계약이 손상되었습니다`);
    }
    return quote as LastKnownPriceQuote;
  });
  return {
    source: raw.source,
    market: raw.market,
    quote_axis: raw.quote_axis,
    quotes,
    ...(raw.query_failed === true ? { query_failed: true } : {}),
    ...(raw.status === "error" ? { status: "error" as const } : {}),
  };
}

export async function getLastKnownPrices(
  stockCodes: string[],
  market: "kr" | "us",
  axis: LastKnownPriceAxis,
  options?: ApiRequestOptions & { storedOnly?: boolean; pollIntervalMs?: number; chartPollIntervalMs?: number },
): Promise<LastKnownPricesResponse> {
  const params = new URLSearchParams({
    codes: stockCodes.join(","),
    market,
    include_stale: "true",
  });
  if (options?.storedOnly) params.set("stored_only","true");
  if (options?.pollIntervalMs) params.set("display_poll_ms",String(options.pollIntervalMs));
  if (options?.chartPollIntervalMs) params.set("chart_poll_ms",String(options.chartPollIntervalMs));
  if (market === "kr") params.set("venue", axis);
  else params.set("session", axis);
  const scope = (response: LastKnownPricesResponse): LastKnownPricesResponse => ({
    ...response, requested_codes: [...stockCodes], ...(options?.storedOnly ? { stored_only: true as const } : {}),
  });
  try {
    return scope(decodeLastKnownPrices(await apiGet<unknown>(
      `/api/markets/realtime/prices?${params.toString()}`, options,
    )));
  } catch (error) {
    if (options?.signal?.aborted || !(error instanceof ApiError) || error.statusCode !== 502) throw error;
    const last = decodeLastKnownPrices(error.payload);
    if (!last.quotes.some(quote => quote.price !== null) ||
        last.market !== market || last.quote_axis !== axis || last.quotes.some(
      (quote) => quote.market !== market || quote.quote_axis !== axis || !stockCodes.includes(quote.symbol),
    )) throw error;
    // This endpoint is display-only. Keep the failed lookup explicit with the saved timestamps.
    return scope({ ...last, status: "error", query_failed: true });
  }
}

type LsRealtimeRequestOptions = ApiRequestOptions & { session?: string };

/** `session` is a query parameter, not a transport option. */
function withoutRealtimeSession(options?: LsRealtimeRequestOptions): ApiRequestOptions | undefined {
  if (!options) return undefined;
  const { session: _session, ...rest } = options;
  return rest;
}

function getLsRealtimeSnapshot<T>(resource: "prices" | "orderbook", stockCodes: string[], market?: SessionQuoteMarket | "us", options?: LsRealtimeRequestOptions): Promise<T> {
  const params = new URLSearchParams({ codes: stockCodes.join(",") });
  if (market) params.set("market", market);
  if (market === "us" && options?.session) params.set("session", options.session);
  return apiGetWithQuery<T>(`/api/markets/realtime/${resource}`, params, withoutRealtimeSession(options));
}

/**
 * LS 버스 현재가 스냅샷. 국장은 `market=J|NX|UN`(거래소 축), 미장은
 * `market=us&session=<active_session>`을 넘긴다. `market` 을 넘기면 게이트웨이가
 * **버스가 그 축을 실제로 싣고 있을 때만** 값을 준다(아니면 present:false +
 * bus_venue 사유). 체결 계열은 축 분해가 없어 통합값을 J 라벨로 되돌려주는
 * 사고가 나기 쉬우므로 항상 넘길 것.
 */
export async function getLsRealtimePrices(stockCodes: string[], market?: SessionQuoteMarket | "us", options?: LsRealtimeRequestOptions): Promise<LsRealtimePricesResponse> {
  return getLsRealtimeSnapshot<LsRealtimePricesResponse>("prices", stockCodes, market, options);
}

// LS realtime 통합 호가 (10-level orderbook from the LS Redis bus).
export interface LsRealtimeOrderbook {
  stock_code: string;
  market: string;
  ask_prices: number[];
  ask_volumes: number[];
  bid_prices: number[];
  bid_volumes: number[];
  total_ask_volume: number;
  total_bid_volume: number;
  /** 호가 시각(현지 벽시계 HHMMSS). 국장은 KST, 미장은 GSH loctime(ET). */
  hotime: string;
  /**
   * `hotime`/`date` 가 **어느 현지 벽시계인지** 자기서술한다
   * (`Asia/Seoul` | `America/New_York`). 이게 없으면 소비자가 시장 접두사로
   * 존을 추측하게 되고, 그게 미장에서 하루 어긋나던 오염의 원인이었다.
   */
  tz?: string;
  /**
   * 스냅샷의 현지 거래일 YYYYMMDD. `hotime` 은 시각만이라 날짜가 없다.
   * **미장 호가(GSH)에는 날짜 필드가 없어** 피드가 수신 시각을 tz 로 환산해
   * 파생한다 — 적용 범위는 호가 스냅샷 한정이다(호가는 본질적으로 "지금").
   */
  date?: string;
  /** 미장 전용 — GSH kortime(한국 호가시각). */
  kor_time?: string;
  recv_ts: number;
  present: boolean;
}

export interface LsRealtimeOrderbookResponse {
  source: string;
  orderbooks: LsRealtimeOrderbook[];
}

/**
 * LS 버스 호가 스냅샷. `market` 을 넘기면 **그 축의 잔량**만 온다 — 통합(UH1)
 * 프레임이 krx_/nxt_/unt_ 세 계열을 한 장에 싣기 때문에 추가 구독 없이 축이 갈린다.
 * 그 축이 없으면 다른 축으로 채우지 않고 present:false 로 온다.
 */
export async function getLsRealtimeOrderbook(stockCodes: string[], market?: SessionQuoteMarket | "us", options?: LsRealtimeRequestOptions): Promise<LsRealtimeOrderbookResponse> {
  return getLsRealtimeSnapshot<LsRealtimeOrderbookResponse>("orderbook", stockCodes, market, options);
}

export type RealtimeSubscriptionState =
  | "subscribed_live" | "axis_pending" | "demand_overflow"
  | "unsupported_venue" | "feed_disconnected" | "closed_session";

export type RealtimeDataState = "live" | "last_known" | "last_known_absent";

export type RealtimeStreamState = {
  subscription_state: RealtimeSubscriptionState;
  data_state: RealtimeDataState;
};

export type RealtimeStreamStates = Partial<RealtimeStreamState> & {
  states?: Record<string, RealtimeStreamState>;
};

export type DeskStreamDemand = {
  tabId: string;
  selectedCode: string;
  sidebarCodes: readonly string[];
};

function addDeskStreamDemand(params: URLSearchParams, demand?: DeskStreamDemand) {
  if (!demand) return;
  params.set("tab_id", demand.tabId);
  params.set("selected_code", demand.selectedCode);
  params.set("sidebar_codes", demand.sidebarCodes.join(","));
}

export function realtimeQuoteStreamUrl(
  stockCodes: string[],
  market?: SessionQuoteMarket | "us",
  demand?: DeskStreamDemand,
  session?: string,
): string {
  const params = new URLSearchParams({ codes: stockCodes.join(",") });
  if (market) params.set("market", market);
  if (session) params.set("session", session === "pre" ? "premarket" : session);
  addDeskStreamDemand(params, demand);
  return buildApiUrl(`/api/markets/realtime/stream?${params.toString()}`);
}

/**
 * LS 실시간 피드 자체의 건강 상태(`md:feed:status`).
 *
 * **호가 스트림이 끊겼을 때만** 부른다. 정상 구간에 상시 폴을 얹으면 아무것도
 * 얻지 못하면서 요청만 는다. 답하는 질문은 "내 브라우저 스트림이 끊긴 것인가,
 * 피드 자체가 죽은 것인가" 하나다 — 사용자에게 보일 사유가 달라진다.
 */
export type RealtimeFeedStatus = {
  configured: boolean;
  reachable?: boolean;
  error?: string;
  status?: Record<string, string | number | boolean | null>;
  slo?: {
    measurement_window?: string;
    read_gap_max_us?: string | number | null;
    publish_errors?: string | number | null;
    reconnects?: string | number | null;
    startup_state?: string | null;
    token_last_success_at?: string | null;
  };
};

export function fetchRealtimeFeedStatus(
  options?: ApiRequestOptions,
): Promise<RealtimeFeedStatus> {
  return apiGet<RealtimeFeedStatus>("/api/markets/realtime/status", options);
}

export function realtimeOrderbookStreamUrl(
  stockCodes: string[],
  market?: SessionQuoteMarket | "us",
  session?: string,
  demand?: DeskStreamDemand,
): string {
  const params = new URLSearchParams();
  params.set("codes", stockCodes.join(","));
  // 호가는 축별로 걸러 오고, 체결(tick)은 버스 축과 같을 때만 온다.
  if (market) params.set("market", market);
  if (session) params.set("session", session === "pre" ? "premarket" : session);
  addDeskStreamDemand(params, demand);
  return buildApiUrl(`/api/markets/realtime/orderbook-stream?${params.toString()}`);
}

// 실시간 VI(변동성완화장치) state (md:vi:active, 한투 H0ST/NX/UNVIC0 기록 하나).
export interface LsRealtimeVI {
  code: string;
  market: string;
  axis?: string; // krx | nxt | unified
  active: boolean;
  kind: string; // 정적 | 동적 | 정적&동적
  vi_gubun: string; // raw 0/1/2/3
  trg_price: string;
  static_ref: string;
  dynamic_ref: string;
  time: string;
  recv_ts: number;
}

export interface LsRealtimeVIResponse {
  source: string;
  active?: LsRealtimeVI[]; // all currently-active VIs of today, every axis
  /** 피드 관문 상태. VI 축(krx·nxt·unified)별 확인 여부 — 미확인이면 「VI 없음」이 아니다. */
  entry_safety?: { vi?: Record<string, { state?: string; measured?: boolean }> };
  entry_safety_query_failed?: boolean;
}

// getLsRealtimeVI returns every currently-active VI across the market (all axes).
export async function getLsRealtimeVI(): Promise<LsRealtimeVIResponse> {
  return apiGet<LsRealtimeVIResponse>(`/api/markets/realtime/vi`);
}

// 실시간 장운영정보 (사이드카/서킷브레이커/임시정지) per axis·market (md:market-status,
// 한투 H0ST/NX/UNMKO0 기록 하나, 오늘 영업일 행만).
export interface LsMarketStatus {
  market: string; // kospi | kosdaq
  axis?: string; // krx | nxt | unified
  jstatus: string;
  sidecar: string; // "on" | "off" | "" (unknown)
  circuit: string; // "on" | "off" | "" (unknown)
  recv_ts: number;
}

export interface LsMarketStatusResponse {
  source: string;
  markets: LsMarketStatus[];
  /** 피드 관문 상태. 축·시장별 장운영 확인 여부 — 미확인이면 「재기동 직후 미확인」이다. */
  entry_safety?: {
    provider?: string;
    connected?: boolean;
    business_date?: string;
    markets?: Record<
      string,
      {
        state?: string;
        measured?: boolean;
        reason?: string;
        last_received_at?: number;
        last_confirmed_at?: number;
        // KIS MKO0 registration ACK (OPSP0000). Attests to the subscription
        // only; the market stays unconfirmed until an operation frame arrives.
        registration_ack_at?: number;
        registration_revision?: number;
        socket?: { connected?: boolean; generation?: number; business_date?: string };
      }
    >;
  };
  entry_safety_query_failed?: boolean;
}

export async function getLsMarketStatus(): Promise<LsMarketStatusResponse> {
  return apiGet<LsMarketStatusResponse>(`/api/markets/realtime/market-status`);
}

// 분봉 상세차트 데이터 소스: 과거=DB 캔들스토어(LS 적재) + 오늘=LS 실시간 피드 병합.
// KIS 분봉을 쓰지 않는다. ts는 진짜 UTC epoch다. N9 메타데이터는 서버가
// 형성 여부와 수신 완전성을 별도로 판정한 값이며 클라이언트가 추측하지 않는다.
export interface TsOhlcBar {
  ts: number;
  o: number;
  h: number;
  l: number;
  c: number;
  v: number;
  capture_coverage?: "complete" | "partial";
  finality?: "forming" | "final";
  source?: string;
}

/**
 * 계열 자기서술 — 국장 일봉/분봉과 미장 차트가 **같은 이름·같은 의미**로 싣는다.
 *
 * `error` 와 `empty_reason` 의 계약(게이트웨이 `market_daily_live.go` 와 동일):
 *  - `error`        = **이 홉이 답을 얻지 못했다**(전송/HTTP/파싱/타임아웃).
 *  - `empty_reason` = 답은 얻었는데 **왜 0행인가**(코어엔진이 만든 한국어 한 문장).
 *  - 0행이면 둘 중 **적어도 하나**는 채워져 있다.
 *  - 소비자 규칙은 배타가 아니라 **우선순위**다: `error` 가 있으면 폴백(더 넓은
 *    세션 문맥 — 규칙 13), 없고 `empty_reason` 만 있으면 폴백을 멈추고 고지한다.
 */
export interface SeriesEmptyFacts extends IntradayCarrier {
  cache_health?: string;
  cache_verified?: boolean;
  cache_reason?: string;
  aftermarket_support: AftermarketSupport | null;
  /** N7-§9-H persistence authority for exactly the returned history rows. */
  persistenceCoverage: PersistenceCoverage;
  error?: string;
  /** 0행의 사유. 행이 있으면 서버가 null 을 준다. */
  empty_reason?: string | null;
  /**
   * 사유의 **기계 분기 어휘**(국장·미장 공용):
   *  - `axis_empty`   : 그 축을 조회했고 자료가 없다 → **축 폴백을 멈추고 고지**.
   *  - `not_ingested` : 우리 적재 결손이다 → 폴백을 계속한다(규칙 15).
   *  - `window`       : 요청 구간에만 없다.
   *  - `fetch_failed` : 장애다 → 더 넓은 세션 문맥으로 폴백(규칙 13).
   * 구버전 서버는 이 필드를 안 주므로 `undefined` = 종전 폴백 동작.
   */
  empty_kind?: "axis_empty" | "not_ingested" | "window" | "fetch_failed" | "history_backfill" | null;
  /** Whole-day rows received this cycle; not verified chart/strategy input. */
  backfill_bars?: number;
  /** 이 축이 아는 가장 최근 봉(YYYYMMDD). */
  latest_bar_date?: string | null;
  /** 그 봉으로부터 오늘까지의 **캘린더** 일수(거래일이 아니다). */
  axis_stale_days?: number | null;
  /** 현재 시장 버킷의 서버 권위 상태. 브라우저가 날짜/세션으로 추측하지 않는다. */
  current_bar_state?: "present" | "not_expected" | "missing_retryable" | "seeded";
  /** 현재 권위 봉의 epoch 초. 봉이 없으면 null. */
  current_bar_ts?: number | null;
  /** 서버가 기대하는 현재 버킷(날짜 또는 epoch 문자열). */
  expected_bucket?: string | null;
  /** 상태를 판정한 UTC RFC3339 시각. */
  state_as_of?: string | null;
  /** 이 상태를 다시 판정해야 하는 UTC RFC3339 시각. */
  retry_at?: string | null;
  /** present/seeded 봉의 출처. */
  current_bar_source?: string | null;
  /** 서버 시장 존으로 판정한 현재 기대 공식 거래일. */
  trading_date?: string | null;
  /** 국장 K|N|U, 미장 official_regular. */
  expected_source_axis?: "K" | "N" | "U" | "official_regular" | null;
  /** provider live leg의 고정 결과 enum. */
  live_leg_outcome?: "bars" | "no_row" | "skipped" | "error" | null;
  live_leg_rows?: number | null;
  skipped_reason?: string | null;
  provider_error_class?: string | null;
  provider_error_message?: string | null;
  provider_failure_reason?: string | null;
  current_bar_finality?: "forming" | "provisional" | "final" | null;
  current_bar_capture_coverage?: "complete" | "partial" | null;
}

export type TodayDisplayContext = Pick<TodayMinuteResponse, "trading_date" | "as_of" | "window" | "execution_windows" | "window_status" | "coverage_status"> & { continuity?: {ts: number; state: string}[] | null };
export interface MinuteCandlesResponse extends SeriesEmptyFacts {
  /** Server display coordinates for reusing this raw 1m input in the today curve. */
  today_context?: TodayDisplayContext;
  chart_acquisition?: import("./chart-observation").MinuteAcquisition;
  minute_display?: import("./chart-observation").ProviderMinuteDisplayInput;
  /** 응답이 밝힌 종목코드(구형 응답은 생략). */
  stock_code?: string;
  source: string;
  venue: string;
  period: string;
  candles: (TsOhlcBar & { stale?: boolean; source_acquired_at?: string | null })[];
}

// 딥 히스토리 기본 요청 봉 수. limit 미전달 시 게이트웨이가 최근 3000봉만 돌려줘
// 축적된 1m 스토어(통합 기준 2만 봉 ≈ 약 1개월)가 차트에 닿지 않던 것을 상향.
// 게이트웨이/엔진 상한은 200k — 페이로드 균형상 2만으로 시작(스크롤 페이지네이션은 추후).
export const MINUTE_CANDLES_DEEP_LIMIT = 20_000;
// 보유 일봉 최장 표본은 10,914행(2026-08-24 재측정)이다. 구 6,000 기본값은
// ALL 범위에서 20여 년을 조용히 잘랐다. 서버 상한(200k)보다 충분히 낮고
// 실제 응답은 보유 행수에서 멈추므로,
// 분봉과 같은 20k 예산으로 전체 이력과 향후 증가 여유를 함께 보존한다.
export const DAILY_CANDLES_DEEP_LIMIT = 20_000;

export async function getMinuteCandles(
  stockCode: string,
  market: SessionQuoteMarket,
  intervalMinutes: number,
  limit: number = MINUTE_CANDLES_DEEP_LIMIT,
  options?: ApiRequestOptions,
  startedAt?: number,
  acquisition?: import("./minute-control").MinuteRead,
): Promise<MinuteCandlesResponse> {
  const params = new URLSearchParams({
    market,
    period: `${Math.max(1, Math.floor(intervalMinutes))}m`,
    limit: `${Math.max(1, Math.floor(limit))}`,
  });
  type Wire = Omit<MinuteCandlesResponse, "persistenceCoverage" | "aftermarket_support"> & { persistence_coverage?: unknown; aftermarket_support?: unknown };
  const url=`/api/markets/realtime/minute-candles/${stockCode}?${params.toString()}`;
  const read=(target:string,requestOptions:ApiRequestOptions|undefined)=>apiGetIntraday<Wire>(target,requestOptions);
  const response=await readMinuteHistory(url,options,startedAt,read,acquisition);
  // 분봉 응답이 다른 종목을 밝히면 이 차트에 쓰지 않는다(종목 필드 생략은 허용).
  if (typeof response.stock_code === "string" && response.stock_code.trim() !== ""
    && krGatewayStockCode(response.stock_code) !== krGatewayStockCode(stockCode)) {
    throw new Error("분봉 응답 확인 실패");
  }
  return {
    ...response,
    aftermarket_support: decodeAftermarketSupport(response.aftermarket_support),
    persistenceCoverage: decodePersistenceCoverage(response.persistence_coverage, {
      asset: "equity_kr", market: "kr", symbol: stockCode, timeframe: params.get("period")!,
    }),
  };
}

// 일/주/월/년봉 상세차트 데이터 소스: 과거=DB 캔들스토어(KRX/NXT 마감 후 적재) +
// 오늘=LS 미확정 봉. 분봉 선례(getMinuteCandles)와 같은 무캐시 경로다 —
// `/quote/daily`는 6시간 캐시라 오늘 봉을 실으면 아침 값이 종일 얼어붙는다.
export interface DailyLiveBar extends TsOhlcBar {
  date: string;
  /** 진행 중(미확정) 봉 — 오늘 일봉이거나 아직 끝나지 않은 주/월/연 버킷. */
  unsettled: boolean;
  /** 확정 대기 중인 공급자 봉. 지난 기간이면 라이브 틱 대상이 아니다. */
  provisional?: boolean;
  daily_display?: { after_high: number | null; after_low: number | null; after_close: number | null; reason: string;
    /** as_of of the server query this value came from (kept finished values keep it); not a trade time. */
    query_as_of?: string | null;
    /** Trade time of the last after-hours row; null when the server does not know it. */
    quoted_at?: string | null;
    answer_version?: number;
    after_obs?: { high: number; low: number; close: number; quoted_at: string | null } | null };
}

export interface DailyLiveCandlesResponse extends SeriesEmptyFacts {
  /** krx D only: after-hours display protocol of the gateway boot that answered. */
  after_display_protocol?: number;
  boot_id?: string;
  source: string;
  stock_code?: string;
  venue: string;
  period: string;
  unsettled_count: number;
  unsettled_source: string | null;
  candles: DailyLiveBar[];
}

export async function getDailyLiveCandles(
  stockCode: string,
  market: SessionQuoteMarket,
  period: "D" | "W" | "M" | "Y",
  limit = DAILY_CANDLES_DEEP_LIMIT,
  options?: ApiRequestOptions,
): Promise<DailyLiveCandlesResponse> {
  const params = new URLSearchParams({
    market,
    period,
    limit: `${Math.max(1, Math.floor(limit))}`,
  });
  type Wire = Omit<DailyLiveCandlesResponse, "persistenceCoverage" | "aftermarket_support"> & { persistence_coverage?: unknown; aftermarket_support?: unknown };
  const response = await apiGetIntraday<Wire>(
    `/api/markets/realtime/daily-candles/${stockCode}?${params.toString()}`,
    options,
  );
  return {
    ...response,
    aftermarket_support: decodeAftermarketSupport(response.aftermarket_support),
    persistenceCoverage: decodePersistenceCoverage(response.persistence_coverage, {
      asset: "equity_kr", market: "kr", symbol: stockCode, timeframe: period,
    }),
  };
}

/** KRX (J) daily after-hours display for the dates the chart shows (from..to, YYYYMMDD), by bar
 * time, with the top-level protocol meta of the answering boot (`after_display_protocol`/`boot_id`).
 * A response naming another stock, venue or period is not this answer: it fails like any bad answer.
 * One that names no stock (an older gateway) is no failure but proves nothing: no display, no meta.
 * A bar outside the asked dates is not used (AC6). */
export async function getKrDailyDisplayRange(
  stockCode: string,
  from: string,
  to: string,
  options?: ApiRequestOptions,
): Promise<{ byTime: Map<number, NonNullable<DailyLiveBar["daily_display"]>>; meta: { after_display_protocol?: unknown; boot_id?: unknown } }> {
  const params = new URLSearchParams({ market: "J", period: "D", from, to, daily_display_from: from });
  const response = await apiGetIntraday<{ candles?: DailyLiveBar[]; venue?: string; period?: string; stock_code?: string; after_display_protocol?: unknown; boot_id?: unknown }>(
    `/api/markets/realtime/daily-candles/${stockCode}?${params.toString()}`,
    options,
  );
  const identity = krAnswerIdentity(response, stockCode, "krx", "D");
  if (identity === "other") throw new Error("장후 범위 응답 확인 실패");
  if (identity === "unproven") return { byTime: new Map(), meta: {} };
  return {
    byTime: new Map((response.candles ?? []).flatMap(bar => bar.daily_display && krInDateSpan(bar.ts, from, to) ? [[bar.ts, bar.daily_display] as const] : [])),
    meta: { after_display_protocol: response.after_display_protocol, boot_id: response.boot_id },
  };
}

export async function getSessionQuote(
  stockCode: string,
  market: SessionQuoteMarket,
  mode?: string,
): Promise<SessionQuoteKisResponse> {
  const params = new URLSearchParams();
  if (mode) {
    params.set("mode", mode);
  }
  params.set("FID_COND_MRKT_DIV_CODE", market);
  params.set("FID_INPUT_ISCD", stockCode);
  return apiGet<SessionQuoteKisResponse>(
    `/api/domestic-stock/quote/inquire-price-2?${params.toString()}`,
  );
}

export async function getInvestorFlow(stockCode: string, mode?: string, scope?: string, options?: ApiRequestOptions): Promise<InvestorFlowResponse> {
  return getDomesticStockQuote<InvestorFlowResponse>("investor-flow", stockCode, { mode, scope }, options);
}

export async function getInvestorAggregateDesk(
  scope: InvestorAggregateDeskScope,
  metric: InvestorAggregateDeskMetric,
  direction: InvestorAggregateDeskDirection,
  mode?: string,
): Promise<InvestorAggregateDeskResponse> {
  const params = new URLSearchParams({
    scope,
    metric,
    direction,
  });
  if (mode) {
    params.set("mode", mode);
  }
  return apiGet<InvestorAggregateDeskResponse>(
    `/api/domestic-stock/quote/investor-aggregate-desk?${params.toString()}`,
  );
}

export async function getDailyChart(
  stockCode: string,
  mode?: string,
  from?: string,
  to?: string,
  period = "D",
  market: SessionQuoteMarket = "J",
  options?: ApiRequestOptions,
): Promise<DailyChartKisResponse> {
  const params = new URLSearchParams();
  if (mode) {
    params.set("mode", mode);
  }
  if (from) {
    params.set("from", from);
  }
  if (to) {
    params.set("to", to);
  }
  params.set("period", period);
  params.set("market", market);
  return apiGet<DailyChartKisResponse>(
    `/api/domestic-stock/quote/daily/${stockCode}?${params.toString()}`,
    options,
  );
}

/** U10: auction values have separate ownership from the orderbook ladder. */
export interface AuctionIndication {
  schema_version: 1;
  symbol: string;
  venue: "krx" | "nxt" | "unified";
  state: "available" | "pending" | "unavailable" | "unconfirmed" | "stale" | "ended" | "invalidated";
  reason: string | null;
  phase: "opening_auction" | "closing_auction" | null;
  source_time: string | null;
  recv_ts: number | null;
  activation_id: string | null;
  expected_price: string | null;
  expected_volume: string | null;
  change_sign: string | null;
  change: string | null;
  change_rate: string | null;
  expected_ask: string | null;
  expected_bid: string | null;
  expected_ask_qty: string | null;
  expected_bid_qty: string | null;
  /** Server time-rule notes (`ended`/`stale` rows may carry the last value and source_time). Display-only. */
  calendar_diagnostics?: string[];
}
export interface AuctionIndicationResponse {
  schema_version: 1;
  capabilities: string[];
  items: AuctionIndication[];
}
export function getAuctionIndication(codes: string[], market: SessionQuoteMarket, options?: ApiRequestOptions): Promise<AuctionIndicationResponse> {
  const params = new URLSearchParams({ codes: codes.join(","), market });
  return apiGet<AuctionIndicationResponse>(`/api/markets/realtime/auction-indication?${params}`, options);
}

// Keep the server calendar window and cache continuity without claiming the
// retired store/feed evidence envelope.
export async function getTodayHistoryCacheMinutes(stockCode: string, market: SessionQuoteMarket, options?: ApiRequestOptions, startedAt?: number, acquisition?: import("./minute-control").MinuteRead) {
  type Wire=MinuteCandlesResponse & { trading_date: string; as_of: string; continuity?: {ts: number; state: string}[] | null }
    & Partial<Pick<TodayMinuteResponse, "window" | "execution_windows" | "window_status" | "coverage_status">>;
  const url=`/api/markets/realtime/minute-candles/${stockCode}?${new URLSearchParams({market,period:"3m",window:"today"})}`;
  const read=(target:string,requestOptions:ApiRequestOptions|undefined)=>apiGetIntraday<Wire>(target,requestOptions);
  return readMinuteHistory(url,options,startedAt,read,acquisition);
}
