import { apiGet, apiPost } from "./client";

export type ContextAvailabilityStatus =
  | "ok"
  | "partial"
  | "empty"
  | "stale"
  | "error";

export type ContextPanelKind =
  | "company_overview"
  | "financials"
  | "broker_reports"
  | "official_filings"
  | "headlines"
  | "community";

export interface ContextPanelSection {
  title: string;
  items?: string[];
  paragraphs?: string[];
}

export interface ContextSourceDescriptor {
  source: string;
  status: ContextAvailabilityStatus | string;
  reliability_tier?: string;
  sample_size?: number | null;
  noise_level?: string;
  market_relevance?: string;
  last_refresh_at?: string | null;
  cache_ttl_seconds?: number | null;
  preview?: string;
}

export interface ContextPanelMeta {
  summary?: string;
  highlights?: string[];
  key_facts?: Array<{
    label: string;
    value: string;
  }>;
  company_profile?: {
    name?: string;
    english_name?: string;
    ticker?: string;
    sector?: string;
    industry?: string;
    market_cap?: string;
    ceo?: string;
    listing_class?: string;
  };
  statement_metrics?: Array<{
    statement: string;
    label: string;
    value: string;
  }>;
  statement_groups?: Array<{
    statement: string;
    metrics: Array<{
      label: string;
      value: string;
      current_value?: string;
      previous_value?: string;
      detail?: string;
      /** "number"(금액, 기본) | "shares"(주식수) | "per_share"(주당 지표 — 백만 스케일 금지) */
      value_format?: string;
    }>;
  }>;
  statement_format?: {
    unit_label?: string;
    currency?: string;
    scale?: string;
    current_period_label?: string;
    previous_period_label?: string;
  };
  statement_history_groups?: Array<{
    id: string;
    title: string;
    category?: string;
    group_kind?: "statement" | "ratio" | string;
    granularity?: string | null;
    status?: string;
    failed_periods?: string[];
    fiscal_calendar?: { fiscal_end_month?: number | null; year_offset?: number | null; note?: string | null };
    ratio_basis?: {
      source?: string; currency?: string; basis?: string; accounting?: string;
      period_start?: string | null; period_end?: string | null; period_kind?: string;
      business_year?: number | null; report_kind?: string;
    };
    unit_label?: string;
    periods: string[];
    note?: string;
    source_diagnostics?: {
      canonical_source?: string;
      source_badge?: string;
      reason?: string;
      not_yet_filed?: boolean;
      unconfirmed?: boolean;
      outage?: boolean;
    };
    series: Array<{
      label: string;
      source_metric?: string;
      formula?: string;
      denominator?: string;
      unit_label?: string;
      value_format?: "number" | "percent" | "multiple" | string;
      values: Array<number | null>;
    }>;
    rows?: Array<{
      label: string;
      source_metric?: string;
      formula?: string;
      denominator?: string;
      unit_label?: string;
      value_format?: "number" | "percent" | "multiple" | string;
      values: Array<number | null>;
    }>;
  }>;
  report_entries?: Array<{
    title: string;
    summary?: string;
    bullets?: string[];
    company?: string;
    broker?: string;
    published_at?: string;
    views?: string;
    link?: string;
    source?: string;
    excerpt?: string;
    category?: string;
    action_entries?: Array<{
      published_at?: string;
      broker?: string;
      action?: string;
      from_grade?: string;
      to_grade?: string;
      link?: string;
      link_label?: string;
    }>;
  }>;
  filing_entries?: Array<{
    title: string;
    link?: string;
    source?: string;
    form?: string;
    filed_at?: string;
    accession_no?: string;
    receipt_date?: string;
    receipt_no?: string;
    summary?: string;
    excerpt?: string;
    bullets?: string[];
    analysis_sections?: Array<{
      title: string;
      items?: string[];
      paragraphs?: string[];
    }>;
  }>;
  headline_entries?: Array<{
    title: string;
    source?: string;
    published_at?: string;
    link?: string;
    excerpt?: string;
    full_excerpt?: string;
    link_status?: string;
  }>;
  community_entries?: Array<{
    title?: string;
    author?: string;
    published_at?: string;
    link?: string;
    excerpt?: string;
    sentiment?: string;
  }>;
  section_count: number;
  paragraph_count: number;
  item_count: number;
  fact_count?: number;
}

export interface ContextPanel {
  kind: ContextPanelKind | string;
  title: string;
  markdown: string;
  status?: ContextAvailabilityStatus | string;
  sections?: ContextPanelSection[];
  meta?: ContextPanelMeta;
  sources?: ContextSourceDescriptor[];
}

export interface ContextPanelResponse extends ContextPanel {
  market?: string;
  ticker?: string;
  warnings?: string[];
  source_timings_ms?: Record<string, number>;
  bundle_status?: ContextAvailabilityStatus | string;
  source_status?: Record<string, ContextAvailabilityStatus | string>;
  stale_reason?: string;
  scope?: string;
  last_refresh_at?: string;
  cache_ttl_seconds?: number;

  /* ── meta 미러 ────────────────────────────────────────────────────────
   * context-service 는 `meta` 의 타입드 키 8종을 **최상위에도 그대로 복사해서**
   * 내보낸다(app.py 의 TYPED_PANEL_META_KEYS + 응답 조립부). 실측(kr/000660
   * community)에서 `meta.community_entries` 와 최상위 `community_entries` 는
   * 같은 배열이다. 어느 쪽이 실릴지 소비자가 추측하지 않도록 두 위치를 모두
   * 선언해 두고, 읽기는 `desk/live/context-panel.ts` 의 `panelEntries()` 로
   * 통일한다(meta 우선 → 최상위 폴백).                                     */
  company_profile?: ContextPanelMeta["company_profile"];
  statement_format?: ContextPanelMeta["statement_format"];
  statement_groups?: ContextPanelMeta["statement_groups"];
  statement_history_groups?: ContextPanelMeta["statement_history_groups"];
  report_entries?: ContextPanelMeta["report_entries"];
  filing_entries?: ContextPanelMeta["filing_entries"];
  headline_entries?: ContextPanelMeta["headline_entries"];
  community_entries?: ContextPanelMeta["community_entries"];
}

export interface ContextHealthResponse {
  status: "ok" | "error" | string;
  service: string;
  data_root?: string;
  bundle_ttl_seconds?: number;
  cache_ttl_seconds?: number;
}

export interface ContextHealthSourceCatalogEntry {
  id: string;
  source: string;
  reliability_tier?: string;
  noise_level?: string;
  market_relevance?: string;
  cache_ttl_seconds?: number | null;
}

export interface ContextHealthBoardProfileGroup {
  bundle: Record<string, boolean | number | string | null>;
  panel: Record<string, boolean | number | string | null>;
}

export interface ContextRecentBundleBuild {
  recorded_at: string;
  bundle_generated_at?: string;
  market: "kr" | "us" | string;
  ticker: string;
  analysis_date?: string;
  scope: string;
  status: ContextAvailabilityStatus | string;
  force_refresh?: boolean;
  build_kind?: string;
  build_elapsed_ms?: number;
  warning_count?: number;
  source_count?: number;
  stale_reason?: string;
  build_error?: string;
  slow_sources?: Array<{
    source: string;
    elapsed_ms: number;
  }>;
}

export interface ContextHealthBoardResponse extends ContextHealthResponse {
  markets: Record<
    "kr" | "us" | string,
    Record<string, ContextHealthSourceCatalogEntry[]>
  >;
  bundle_scopes: string[];
  profiles: Record<"kr" | "us" | string, ContextHealthBoardProfileGroup>;
  recent_builds?: ContextRecentBundleBuild[];
}

export interface ContextBundle {
  status: ContextAvailabilityStatus | string;
  market: "kr" | "us";
  ticker: string;
  analysis_date: string;
  generated_at: string;
  cache_ttl_seconds?: number;
  overview: Record<string, unknown>;
  source_status: Record<string, ContextAvailabilityStatus | string>;
  source_timings_ms?: Record<string, number>;
  warnings: string[];
  market_summary_cards?: Array<{
    id: string;
    title: string;
    description?: string;
    links?: Array<{
      label: string;
      href: string;
    }>;
    sections: Array<{
      title: string;
      source?: string;
      metrics?: Array<{
        label: string;
        value: string;
      }>;
      items?: string[];
      notes?: string[];
      links?: Array<{
        label: string;
        href: string;
      }>;
      ladder_rows?: Array<{
        level: string;
        bid_price: string;
        bid_volume: string;
        ask_price: string;
        ask_volume: string;
      }>;
    }>;
  }>;
  analyst_blocks: Record<string, Record<string, string>>;
  panels: {
    company_overview: ContextPanel;
    financials: ContextPanel;
    broker_reports: ContextPanel;
    official_filings: ContextPanel;
    headlines: ContextPanel;
    community: ContextPanel;
  };
}

export interface ContextPrefetchResponse {
  status: ContextAvailabilityStatus | string;
  market: "kr" | "us";
  ticker: string;
  analysis_date: string;
  requested_scopes: string[];
  warmed_scopes: string[];
  failed_scopes: Array<{
    scope: string;
    error: string;
  }>;
  scope_status: Record<string, ContextAvailabilityStatus | string>;
  cache_ttl_seconds?: number;
  elapsed_ms?: number;
}

export interface ContextUpdatesResponse {
  has_update: boolean;
  generated_at: string | null;
  bundle?: ContextBundle;
}

// Lightweight poll: tells the client whether the background refresher has produced a
// newer revision than `since` (the last generated_at it displayed), so new data can be
// surfaced as it arrives without a fixed-cadence full refetch.
export async function getContextUpdates(params: {
  market: "kr" | "us";
  ticker: string;
  analysisDate: string;
  since?: string | null;
  scope?: string;
}): Promise<ContextUpdatesResponse> {
  const search = new URLSearchParams({ analysis_date: params.analysisDate });
  if (params.since) {
    search.set("since", params.since);
  }
  if (params.scope) {
    search.set("scope", params.scope);
  }
  return apiGet<ContextUpdatesResponse>(
    `/api/context/${encodeURIComponent(params.market)}/${encodeURIComponent(params.ticker)}/updates?${search.toString()}`,
  );
}

export async function getContextHealthBoard(): Promise<ContextHealthBoardResponse> {
  return apiGet<ContextHealthBoardResponse>("/api/context/health/board");
}

export async function getContextPanel(params: {
  market: "kr" | "us";
  ticker: string;
  analysisDate: string;
  panel:
    | "company-overview"
    | "financials"
    | "reports"
    | "official"
    | "headlines"
    | "community";
  forceRefresh?: boolean;
  /**
   * 요청 취소용. 기업개요/공시/리포트 패널은 콜드 빌드가 6~17초라 종목을 바꾸면
   * 이전 종목 요청이 그만큼 살아 있는다 — 데스크 라이브 어댑터가 도메인 effect
   * 정리 시점에 abort 한다. 지정하지 않으면 종전 경로(`apiGet`) 그대로다.
   */
  signal?: AbortSignal;
}): Promise<ContextPanelResponse> {
  const search = new URLSearchParams({ analysis_date: params.analysisDate });
  if (params.forceRefresh) {
    search.set("force_refresh", "true");
  }
  const path = `/api/context/${encodeURIComponent(params.market)}/${encodeURIComponent(params.ticker)}/${params.panel}?${search.toString()}`;
  return apiGet<ContextPanelResponse>(path, { signal: params.signal });
}

export async function prefetchContextPanels(params: {
  market: "kr" | "us";
  ticker: string;
  analysisDate: string;
  scopes?: string[];
  forceRefresh?: boolean;
}): Promise<ContextPrefetchResponse> {
  const search = new URLSearchParams({ analysis_date: params.analysisDate });
  return apiPost<ContextPrefetchResponse>(
    `/api/context/${encodeURIComponent(params.market)}/${encodeURIComponent(params.ticker)}/prefetch?${search.toString()}`,
    {
      scopes: params.scopes ?? [],
      force_refresh: params.forceRefresh ?? false,
    },
  );
}

export async function refreshContextBundle(params: {
  market: "kr" | "us";
  ticker: string;
  analysisDate: string;
  scope?: string;
}): Promise<ContextBundle> {
  const search = new URLSearchParams({
    analysis_date: params.analysisDate,
    scope: params.scope ?? "bundle",
  });
  return apiPost<ContextBundle>(
    `/api/context/${encodeURIComponent(params.market)}/${encodeURIComponent(params.ticker)}/refresh?${search.toString()}`,
  );
}
