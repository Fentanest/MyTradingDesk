from __future__ import annotations

from datetime import datetime, timedelta
from typing import Any, Callable

from .common import merge_markdown_blocks


from .bundle_builder import build_bundle_status, build_panel_sources, resolve_scope_groups


def _enrich_us_report_entries(panel: dict[str, Any], *, normalized_ticker: str) -> dict[str, Any]:
    meta = panel.get("meta")
    if not isinstance(meta, dict):
        return panel
    entries = meta.get("report_entries")
    if not isinstance(entries, list):
        return panel

    enriched: list[dict[str, Any]] = []
    trailing_report_context: dict[str, str] = {}
    for raw_entry in entries:
        if not isinstance(raw_entry, dict):
            enriched.append(raw_entry)
            continue
        entry = dict(raw_entry)
        title = str(entry.get("title") or "").strip()
        lowered_title = title.lower()
        broker = str(entry.get("broker") or "").strip()
        source = str(entry.get("source") or "").strip()
        company = str(entry.get("company") or "").strip()
        published_at = str(entry.get("published_at") or "").strip()

        if broker.lower() in {"none", "null", "nan"}:
            broker = ""
            entry["broker"] = ""

        if not company:
            entry["company"] = normalized_ticker
        if not source and (
            "broker" in lowered_title
            or "recommendation" in lowered_title
            or "rating" in lowered_title
            or broker
        ):
            entry["source"] = "브로커 코멘터리 다이제스트"
        elif (
            not source
            and title in {"Headings discovered", "Prioritized body paragraphs", "Body excerpts"}
            and trailing_report_context.get("source")
        ):
            entry["source"] = trailing_report_context["source"]
        if (
            not published_at
            and title in {"Headings discovered", "Prioritized body paragraphs", "Body excerpts"}
            and trailing_report_context.get("published_at")
        ):
            entry["published_at"] = trailing_report_context["published_at"]

        resolved_source = str(entry.get("source") or "").strip()
        resolved_published_at = str(entry.get("published_at") or "").strip()
        if (
            resolved_source == "SEC 공시 본문"
            or "official sec filing body" in lowered_title
            or "sec filing body" in lowered_title
        ):
            trailing_report_context = {
                "source": resolved_source or "SEC 공시 본문",
                "published_at": resolved_published_at,
            }
        enriched.append(entry)

    meta["report_entries"] = enriched
    panel["meta"] = meta
    return panel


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
    return {
        "filings_markdown": merge_markdown_blocks(
            official_filing_body_block,
            official_note_sections_block,
        ),
        "reports_markdown": broker_reports_block,
        "community_markdown": merge_markdown_blocks(
            stocktwits_block,
            reddit_block,
        ),
        "headlines_markdown": merge_markdown_blocks(
            company_news_block,
            global_news_block,
        ),
    }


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
    return build_panel_sources(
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
