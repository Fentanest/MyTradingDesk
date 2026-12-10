from __future__ import annotations

from collections.abc import Callable
from typing import Any

from .common import TaskReturn

US_GROUP_TASKS: dict[str, set[str]] = {
    "overview": {"company_overview"},
    "news": {
        "company_news",
        "global_news",
        "broker_reports",
        "us_macro_regime",
        "prediction_markets",
        "rate_expectations",
    },
    "community": {"stocktwits", "reddit"},
    "official": {"official_filing_body", "official_note_sections"},
    "financials": {"financial_statements", "insider_activity", "alt_data"},
    "reports": {"broker_reports"},
    "market": {"market_microstructure", "technical_indicators"},
}


def build_us_named_tasks(
    *,
    enabled_tasks: set[str],
    ticker: str,
    start_date: str,
    analysis_date: str,
    profile: Any,
    get_company_news_fn: Callable[..., str],
    get_global_news_yfinance_fn: Callable[..., str],
    fetch_stocktwits_messages_fn: Callable[..., str],
    fetch_reddit_posts_fn: Callable[..., str],
    get_us_financial_statements_block_fn: Callable[..., str],
    get_official_filing_body_fn: Callable[..., str],
    get_official_note_sections_fn: Callable[..., str],
    get_broker_reports_fn: Callable[..., str],
    fetch_us_macro_regime_fn: Callable[..., str],
    fetch_us_insider_activity_fn: Callable[..., str],
    fetch_us_alt_data_fn: Callable[..., str],
    fetch_prediction_markets_fn: Callable[..., TaskReturn],
    fetch_rate_expectations_fn: Callable[..., TaskReturn],
    get_fundamentals_fn: Callable[..., str],
    get_market_microstructure_overview_fn: Callable[..., str],
    get_technical_indicators_fn: Callable[..., str],
) -> dict[str, Callable[[], TaskReturn]]:
    return {
        name: task
        for name, task in {
            "company_news": lambda: get_company_news_fn(
                ticker,
                start_date,
                analysis_date,
                limit=profile.company_news_limit,
            ),
            "global_news": lambda: get_global_news_yfinance_fn(
                analysis_date,
                look_back_days=profile.global_news_look_back_days,
                limit=profile.global_news_limit,
            ),
            "stocktwits": lambda: fetch_stocktwits_messages_fn(
                ticker,
                limit=profile.stocktwits_limit,
                timeout=profile.stocktwits_timeout_seconds,
                analysis_date=analysis_date,
                look_back_days=profile.stocktwits_look_back_days,
            ),
            "reddit": lambda: fetch_reddit_posts_fn(
                ticker,
                limit_per_sub=profile.reddit_limit_per_sub,
                timeout=profile.reddit_timeout_seconds,
                inter_request_delay=profile.reddit_inter_request_delay,
                analysis_date=analysis_date,
                look_back_days=profile.reddit_look_back_days,
            ),
            "financial_statements": lambda: get_us_financial_statements_block_fn(
                ticker,
                analysis_date,
                max_lines_per_section=profile.financial_statement_max_lines_per_section,
            ),
            "official_filing_body": lambda: get_official_filing_body_fn(
                ticker,
                analysis_date,
                max_headings=profile.official_filing_max_headings,
                max_paragraphs=profile.official_filing_max_paragraphs,
            ),
            "official_note_sections": lambda: get_official_note_sections_fn(
                ticker,
                analysis_date,
                max_sections=profile.official_note_max_sections,
                max_paragraphs=profile.official_note_max_paragraphs,
            ),
            "broker_reports": lambda: get_broker_reports_fn(
                ticker,
                analysis_date,
                limit=profile.broker_report_limit,
            ),
            "us_macro_regime": lambda: fetch_us_macro_regime_fn(analysis_date),
            "insider_activity": lambda: fetch_us_insider_activity_fn(ticker, analysis_date),
            "alt_data": lambda: fetch_us_alt_data_fn(ticker, analysis_date),
            "prediction_markets": lambda: fetch_prediction_markets_fn("us", analysis_date),
            "rate_expectations": lambda: fetch_rate_expectations_fn("us", analysis_date),
            "company_overview": lambda: get_fundamentals_fn(
                ticker,
                analysis_date,
                max_fields=profile.fundamentals_max_fields,
            ),
            "market_microstructure": lambda: get_market_microstructure_overview_fn(
                ticker,
                analysis_date,
                options_expiries_limit=profile.market_microstructure_options_expiries_limit,
            ),
            "technical_indicators": lambda: get_technical_indicators_fn(
                ticker,
                analysis_date,
            ),
        }.items()
        if name in enabled_tasks
    }
