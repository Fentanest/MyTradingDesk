from __future__ import annotations

from typing import Any

from . import us_support
from .us_builder import build_us_bundle as build_us_bundle_impl
from .us_task_registry import US_GROUP_TASKS
from .adapters.us_sources import (
    fetch_reddit_posts,
    fetch_stocktwits_messages,
    get_broker_reports,
    get_financial_statement_details_sec,
    get_fundamentals,
    get_technical_indicators,
    get_global_news_yfinance,
    get_market_microstructure_overview,
    get_company_news as get_company_news_imported,
    get_news_yfinance,
    get_official_filing_body,
    get_official_note_sections,
)
from .adapters.prediction_markets import (
    fetch_fed_prediction_markets,
    prediction_markets_error_result,
)
from .adapters.rates_futures import fetch_fed_funds_curve, rates_futures_error_result
from .adapters.us_finnhub import fetch_alt_data, fetch_insider_activity
from .adapters.us_macro_regime import fetch_us_macro_regime
from .adapters.statement_history import build_statement_history_groups

# Keep original references to detect monkeypatching
_get_news_yfinance_original = get_news_yfinance

def get_company_news(ticker: str, start_date: str, end_date: str, limit: int = 8) -> str:
    current_get_news_yfinance = globals().get("get_news_yfinance")
    if current_get_news_yfinance is not _get_news_yfinance_original:
        return current_get_news_yfinance(ticker, start_date, end_date, limit=limit)
    return get_company_news_imported(ticker, start_date, end_date, limit=limit)

from .common import (
    build_panel,
    build_market_summary_cards,
    build_source_descriptor,
    is_placeholder,
    merge_markdown_blocks,
    now_iso,
    resolve_source_block_result,
    resolve_task_output,
    run_named_tasks,
)
from ..config import get_settings, get_us_context_scope_profile

def _enrich_us_report_entries(panel: dict[str, Any], *, normalized_ticker: str) -> dict[str, Any]:
    return us_support._enrich_us_report_entries(
        panel,
        normalized_ticker=normalized_ticker,
    )


def _seven_days_back(analysis_date: str) -> str:
    return us_support._seven_days_back(analysis_date)


def _resolve_scope_groups(scope: str) -> set[str]:
    return us_support._resolve_scope_groups(scope)


def _normalize_us_context_ticker(ticker: str) -> str:
    return us_support._normalize_us_context_ticker(ticker)


def build_us_bundle(ticker: str, analysis_date: str, scope: str = "bundle") -> dict[str, Any]:
    return build_us_bundle_impl(
        ticker,
        analysis_date,
        scope=scope,
        group_tasks=US_GROUP_TASKS,
        get_settings_fn=get_settings,
        now_iso_fn=now_iso,
        seven_days_back_fn=_seven_days_back,
        normalize_ticker_fn=_normalize_us_context_ticker,
        resolve_scope_groups_fn=_resolve_scope_groups,
        get_scope_profile_fn=get_us_context_scope_profile,
        run_named_tasks_fn=run_named_tasks,
        resolve_task_output_fn=resolve_task_output,
        resolve_source_block_result_fn=resolve_source_block_result,
        get_company_news_fn=get_company_news,
        get_global_news_yfinance_fn=get_global_news_yfinance,
        fetch_stocktwits_messages_fn=fetch_stocktwits_messages,
        fetch_reddit_posts_fn=fetch_reddit_posts,
        get_us_financial_statements_block_fn=_get_us_financial_statements_block,
        get_official_filing_body_fn=get_official_filing_body,
        get_official_note_sections_fn=get_official_note_sections,
        get_broker_reports_fn=get_broker_reports,
        fetch_us_macro_regime_fn=fetch_us_macro_regime,
        fetch_us_insider_activity_fn=fetch_insider_activity,
        fetch_us_alt_data_fn=fetch_alt_data,
        fetch_prediction_markets_fn=fetch_fed_prediction_markets,
        prediction_markets_error_result_fn=prediction_markets_error_result,
        fetch_rate_expectations_fn=fetch_fed_funds_curve,
        rate_expectations_error_result_fn=rates_futures_error_result,
        get_fundamentals_fn=get_fundamentals,
        get_market_microstructure_overview_fn=get_market_microstructure_overview,
        get_technical_indicators_fn=get_technical_indicators,
        build_us_markdown_blocks_fn=us_support._build_us_markdown_blocks,
        build_us_status_bundle_fn=us_support._build_us_status_bundle,
        build_us_panel_sources_fn=us_support._build_us_panel_sources,
        build_panel_fn=build_panel,
        build_statement_history_groups_fn=build_statement_history_groups,
        enrich_us_report_entries_fn=_enrich_us_report_entries,
        build_market_summary_cards_fn=build_market_summary_cards,
        build_source_descriptor_fn=build_source_descriptor,
        merge_markdown_blocks_fn=merge_markdown_blocks,
    )


def _get_us_financial_statements_block(
    ticker: str,
    analysis_date: str,
    *,
    max_lines_per_section: int = 12,
) -> str:
    return us_support._get_us_financial_statements_block(
        ticker,
        analysis_date,
        max_lines_per_section=max_lines_per_section,
        official_fetcher=get_financial_statement_details_sec,
        placeholder_checker=is_placeholder,
    )
