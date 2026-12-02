from __future__ import annotations

from collections.abc import Callable
from datetime import datetime, timedelta
from typing import Any

from .bundle_builder import (
    build_bundle_status,
    build_panel_sources,
    resolve_scope_groups,
)
from .common import merge_markdown_blocks
from .report_entry_enrichment import US_REPORT_ENTRY_SPEC, enrich_report_entries


def _enrich_us_report_entries(panel: dict[str, Any], *, normalized_ticker: str) -> dict[str, Any]:
    return enrich_report_entries(
        panel, normalized_ticker=normalized_ticker, spec=US_REPORT_ENTRY_SPEC,
    )


def _seven_days_back(analysis_date: str) -> str:
    return (datetime.strptime(analysis_date, "%Y-%m-%d") - timedelta(days=7)).strftime("%Y-%m-%d")


def _resolve_scope_groups(scope: str) -> set[str]:
    return resolve_scope_groups(scope)


def _normalize_us_context_ticker(ticker: str) -> str:
    return (ticker or "").strip().upper()


def _get_us_financial_statements_block(
    ticker: str,
    analysis_date: str,
    *,
    max_lines_per_section: int,
    official_fetcher: Callable[..., str],
    placeholder_checker: Callable[[str | None], bool],
) -> str:
    official_block = official_fetcher(
        ticker,
        analysis_date,
        max_lines_per_section=max_lines_per_section,
    )
    if not placeholder_checker(official_block):
        return official_block
    return official_block


def _build_us_markdown_blocks(
    *,
    company_news_block: str,
    global_news_block: str,
    stocktwits_block: str,
    reddit_block: str,
    official_filing_body_block: str,
    official_note_sections_block: str,
    broker_reports_block: str,
) -> dict[str, str]:
    community = merge_markdown_blocks(stocktwits_block, reddit_block)
    unavailable = [
        block.strip()
        for block in (stocktwits_block, reddit_block)
        if _is_social_unavailable(block)
    ]
    if community or len(unavailable) == 2:
        community = "\n\n".join(filter(None, (community, *unavailable)))
    return {
        "filings_markdown": merge_markdown_blocks(
            official_filing_body_block,
            official_note_sections_block,
        ),
        "reports_markdown": broker_reports_block,
        "community_markdown": community,
        "headlines_markdown": merge_markdown_blocks(
            company_news_block,
            global_news_block,
        ),
    }


def _is_social_unavailable(block: str) -> bool:
    return block.strip().lower().startswith(("<stocktwits unavailable", "<reddit unavailable for "))


def _build_us_status_bundle(
    *,
    included_groups: set[str],
    task_errors: dict[str, Exception],
    company_overview_block: str,
    company_news_block: str,
    global_news_block: str,
    broker_reports_block: str,
    stocktwits_block: str,
    reddit_block: str,
    official_financial_statement_block: str,
    filings_markdown: str,
    reports_markdown: str,
    community_markdown: str,
    market_microstructure_block: str,
) -> tuple[str, dict[str, str]]:
    return build_bundle_status(
        included_groups=included_groups, task_errors=task_errors,
        group_blocks={
            'overview': [company_overview_block],
            'news': [company_news_block, global_news_block, broker_reports_block],
            'community': [community_markdown],
            'official': [filings_markdown],
            'financials': [official_financial_statement_block],
            'reports': [reports_markdown],
            'market': [market_microstructure_block],
        },
        group_tasks={
            'overview': {'company_overview'},
            'news': {'global_news', 'broker_reports', 'company_news'},
            'community': {'stocktwits', 'reddit'},
            'official': {'official_note_sections', 'official_filing_body'},
            'financials': {'financial_statements'},
            'reports': {'broker_reports'},
            'market': {'market_microstructure'},
        },
    )


def _build_us_panel_sources(
    *,
    generated_at: str,
    cache_ttl_seconds: int,
    company_overview_block: str,
    official_financial_statement_block: str,
    broker_reports_block: str,
    official_filing_body_block: str,
    official_note_sections_block: str,
    company_news_block: str,
    global_news_block: str,
    stocktwits_block: str,
    reddit_block: str,
) -> dict[str, list[dict[str, Any]]]:
    panel_sources = build_panel_sources(
        generated_at=generated_at, cache_ttl_seconds=cache_ttl_seconds,
        sources={
            'company_overview': [
                ('Finnhub company profile2 + metric', company_overview_block, 'Medium', 'Low', 'High'),
            ],
            'financials': [
                ('SEC XBRL / fallback financials', official_financial_statement_block, 'High', 'Low', 'High'),
            ],
            'broker_reports': [
                ('Finnhub recommendation and earnings surprises', broker_reports_block, 'Medium', 'Low', 'High'),
            ],
            'official_filings': [
                ('SEC filing body', official_filing_body_block, 'High', 'Low', 'High'),
                ('SEC note sections', official_note_sections_block, 'High', 'Low', 'High'),
            ],
            'headlines': [
                ('Finnhub company news', company_news_block, 'High', 'Low', 'High'),
                ('Finnhub global news', global_news_block, 'Medium', 'Medium', 'Medium'),
                ('Broker reports', broker_reports_block, 'Medium', 'Low', 'High'),
            ],
            'community': [
                ('StockTwits', stocktwits_block, 'Medium', 'High', 'High'),
                ('Reddit', reddit_block, 'Low', 'High', 'Medium'),
            ],
        },
    )
    for source, block in zip(panel_sources["community"], (stocktwits_block, reddit_block), strict=True):
        if _is_social_unavailable(block) or block.startswith(("StockTwits live collection failed", "Reddit live collection failed")):
            source["status"] = "unavailable"
            source["preview"] = block.strip().splitlines()[0]
    return panel_sources
