from __future__ import annotations

from .common_yfinance import yf_retry
from .kr_global_news import fetch_global_wire_news
from .kr_index import fetch_kr_index_context
from .kr_krx import get_listing_info_krx, get_market_snapshot_krx, resolve_korean_ticker_symbol
from .kr_microstructure import (
    get_domestic_price_snapshot_ls,
    get_market_microstructure_overview,
    get_short_interest_data,
)
from .kr_naver import fetch_naver_finance_company_news, fetch_naver_stock_discussion
from .kr_official import (
    get_company_overview_dart,
    get_industry_code_dart,
    get_financial_statement_details_dart,
    get_normalized_insider_activity_dart,
    get_prioritized_note_sections_dart,
    get_recent_disclosures_dart,
    get_recent_periodic_report_body_dart,
)
from .kr_policy import fetch_korean_policy_feeds
from .kr_research import (
    get_broker_reports,
    get_earnings_call_transcript_with_options,
)
from .kr_technical import get_kr_technical_indicators
from .kr_thinkpool import fetch_thinkpool_issue_news_report_snapshot, fetch_thinkpool_stock_discussion
from .kr_toss import fetch_toss_stock_community

get_official_note_sections = get_prioritized_note_sections_dart


def get_earnings_call_transcript(
    ticker: str,
    curr_date: str | None = None,
    *,
    include_fallback_body: bool = True,
    fallback_max_headings: int = 6,
    fallback_max_paragraphs: int = 10,
) -> str:
    return get_earnings_call_transcript_with_options(
        ticker,
        curr_date,
        include_fallback_body=include_fallback_body,
        fallback_max_headings=fallback_max_headings,
        fallback_max_paragraphs=fallback_max_paragraphs,
    )

__all__ = [
    "fetch_global_wire_news",
    "fetch_kr_index_context",
    "fetch_korean_policy_feeds",
    "fetch_naver_finance_company_news",
    "fetch_naver_stock_discussion",
    "fetch_thinkpool_issue_news_report_snapshot",
    "fetch_thinkpool_stock_discussion",
    "fetch_toss_stock_community",
    "get_broker_reports",
    "get_company_overview_dart",
    "get_domestic_price_snapshot_ls",
    "get_earnings_call_transcript",
    "get_financial_statement_details_dart",
    "get_industry_code_dart",
    "get_kr_technical_indicators",
    "get_listing_info_krx",
    "get_market_microstructure_overview",
    "get_market_snapshot_krx",
    "get_short_interest_data",
    "get_normalized_insider_activity_dart",
    "get_official_note_sections",
    "get_prioritized_note_sections_dart",
    "get_recent_disclosures_dart",
    "get_recent_periodic_report_body_dart",
    "resolve_korean_ticker_symbol",
    "yf_retry",
]
