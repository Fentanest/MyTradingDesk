from __future__ import annotations

from typing import Any

from . import kr_support
from .kr_builder import build_kr_bundle as build_kr_bundle_impl
from .kr_task_registry import KR_GROUP_TASKS
from .adapters.kr_macro_linkage import fetch_us_kr_macro_linkage
from .adapters.prediction_markets import (
    fetch_fed_prediction_markets,
    prediction_markets_error_result,
)
from .adapters.rates_futures import fetch_fed_funds_curve, rates_futures_error_result
from .adapters.kr_sources import (
    fetch_global_wire_news,
    fetch_kr_index_context,
    fetch_korean_policy_feeds,
    fetch_naver_finance_company_news,
    fetch_naver_stock_discussion,
    fetch_thinkpool_issue_news_report_snapshot,
    fetch_thinkpool_stock_discussion,
    fetch_toss_stock_community,
    get_broker_reports,
    get_company_overview_dart,
    get_domestic_price_snapshot_ls,
    get_earnings_call_transcript,
    get_financial_statement_details_dart,
    get_industry_code_dart,
    get_kr_technical_indicators,
    get_listing_info_krx,
    get_market_microstructure_overview,
    get_official_note_sections,
    get_market_snapshot_krx,
    get_normalized_insider_activity_dart,
    get_prioritized_note_sections_dart,
    get_recent_disclosures_dart,
    get_recent_periodic_report_body_dart,
    resolve_korean_ticker_symbol,
    yf_retry,
)
from .adapters.statement_history import build_statement_history_groups

from .common import (
    build_panel,
    build_market_summary_cards,
    build_source_descriptor,
    is_placeholder,
    merge_markdown_blocks,
    now_iso,
    parse_simple_headlines,
    resolve_source_block_result,
    resolve_task_output,
    run_named_tasks,
)
from ..config import get_kr_context_scope_profile, get_settings

def _enrich_kr_report_entries(
    panel: dict[str, Any],
    *,
    normalized_ticker: str,
    default_company_name: str = "",
) -> dict[str, Any]:
    return kr_support._enrich_kr_report_entries(
        panel,
        normalized_ticker=normalized_ticker,
        default_company_name=default_company_name,
    )


def _derive_kr_company_name(
    *,
    normalized_ticker: str,
    analysis_date: str,
    company_overview_panel: dict[str, Any] | None = None,
) -> str:
    return kr_support._derive_kr_company_name(
        normalized_ticker=normalized_ticker,
        analysis_date=analysis_date,
        company_overview_panel=company_overview_panel,
        overview_fetcher=get_company_overview_dart,
        panel_builder=build_panel,
        placeholder_checker=is_placeholder,
        company_query_resolver=_resolve_company_query,
    )


def _seven_days_back(analysis_date: str) -> str:
    return kr_support._seven_days_back(analysis_date)


def _resolve_company_query(ticker: str) -> str:
    return kr_support._resolve_company_query(ticker, yf_retry_fn=yf_retry)


def _normalize_kr_context_ticker(ticker: str, analysis_date: str) -> str:
    return kr_support._normalize_kr_context_ticker(
        ticker,
        analysis_date,
        ticker_resolver=resolve_korean_ticker_symbol,
    )


def _resolve_scope_groups(scope: str) -> set[str]:
    return kr_support._resolve_scope_groups(scope)


def build_kr_bundle(ticker: str, analysis_date: str, scope: str = "bundle") -> dict[str, Any]:
    return build_kr_bundle_impl(
        ticker,
        analysis_date,
        scope=scope,
        group_tasks=KR_GROUP_TASKS,
        get_settings_fn=get_settings,
        now_iso_fn=now_iso,
        seven_days_back_fn=_seven_days_back,
        normalize_ticker_fn=_normalize_kr_context_ticker,
        resolve_scope_groups_fn=_resolve_scope_groups,
        get_scope_profile_fn=get_kr_context_scope_profile,
        resolve_company_query_fn=_resolve_company_query,
        run_named_tasks_fn=run_named_tasks,
        resolve_task_output_fn=resolve_task_output,
        resolve_source_block_result_fn=resolve_source_block_result,
        parse_simple_headlines_fn=parse_simple_headlines,
        fetch_naver_finance_company_news_fn=fetch_naver_finance_company_news,
        fetch_global_wire_news_fn=fetch_global_wire_news,
        fetch_kr_index_context_fn=fetch_kr_index_context,
        get_industry_code_dart_fn=get_industry_code_dart,
        fetch_prediction_markets_fn=fetch_fed_prediction_markets,
        prediction_markets_error_result_fn=prediction_markets_error_result,
        fetch_rate_expectations_fn=fetch_fed_funds_curve,
        rate_expectations_error_result_fn=rates_futures_error_result,
        fetch_naver_stock_discussion_fn=fetch_naver_stock_discussion,
        fetch_thinkpool_stock_discussion_fn=fetch_thinkpool_stock_discussion,
        fetch_thinkpool_issue_news_report_snapshot_fn=fetch_thinkpool_issue_news_report_snapshot,
        fetch_toss_stock_community_fn=fetch_toss_stock_community,
        get_recent_disclosures_dart_fn=get_recent_disclosures_dart,
        fetch_korean_policy_feeds_fn=fetch_korean_policy_feeds,
        fetch_us_kr_macro_linkage_fn=fetch_us_kr_macro_linkage,
        get_normalized_insider_activity_dart_fn=get_normalized_insider_activity_dart,
        get_company_overview_dart_fn=get_company_overview_dart,
        get_listing_info_krx_fn=get_listing_info_krx,
        get_financial_statement_details_dart_fn=get_financial_statement_details_dart,
        get_recent_periodic_report_body_dart_fn=get_recent_periodic_report_body_dart,
        get_prioritized_note_sections_dart_fn=get_prioritized_note_sections_dart,
        get_broker_reports_fn=get_broker_reports,
        get_earnings_call_transcript_fn=get_earnings_call_transcript,
        get_market_snapshot_krx_fn=get_market_snapshot_krx,
        get_domestic_price_snapshot_ls_fn=get_domestic_price_snapshot_ls,
        get_market_microstructure_overview_fn=get_market_microstructure_overview,
        get_kr_technical_indicators_fn=get_kr_technical_indicators,
        build_kr_markdown_blocks_fn=kr_support._build_kr_markdown_blocks,
        build_kr_status_bundle_fn=kr_support._build_kr_status_bundle,
        build_kr_panel_sources_fn=kr_support._build_kr_panel_sources,
        build_panel_fn=build_panel,
        build_statement_history_groups_fn=build_statement_history_groups,
        enrich_kr_report_entries_fn=_enrich_kr_report_entries,
        derive_kr_company_name_fn=_derive_kr_company_name,
        build_market_summary_cards_fn=build_market_summary_cards,
        build_source_descriptor_fn=build_source_descriptor,
        merge_markdown_blocks_fn=merge_markdown_blocks,
    )
