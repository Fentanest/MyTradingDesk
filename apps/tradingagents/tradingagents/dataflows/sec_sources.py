"""SEC helpers for US-listed equities.

These functions retain the offline SEC parsing/rendering compatibility surface.
Live SEC egress is owned exclusively by context-service, whose maintenance
lease and sent/skipped ledger can prove a single allowed probe. TradingAgents
must consume the pre-fetched context bundle; legacy explicit tools fail closed
instead of opening an uncoordinated second SEC connection.

The renderers focus on:

1. recent filing body extraction from the latest 10-Q/10-K/8-K
2. dedicated 10-Q / 10-K note-section identification
3. prioritized paragraph selection for long-form filing analysis
"""

from __future__ import annotations

import logging
import os
from collections.abc import Iterable
from datetime import datetime
from pathlib import Path
from typing import Any

from mtd_shared import sec_xbrl_core
from mtd_shared.atomic_io import (
    cache_path as _atomic_cache_path,
)
from mtd_shared.atomic_io import (
    is_cache_stale as _atomic_is_cache_stale,
)
from mtd_shared.atomic_io import (
    load_cached_json as _load_cached_json,
)
from mtd_shared.atomic_io import (
    save_cached_json as _save_cached_json,
)
from mtd_shared.dates import parse_ymd_datetime
from mtd_shared.disclosure_notes import (
    SEC_FILING_PRIORITY_KEYWORDS,
    extract_sec_note_sections,
    is_sec_note_heading,
    is_sec_stop_heading,
    looks_like_sec_heading,
    score_sec_paragraph,
)

from .config import get_config

logger = logging.getLogger(__name__)

_SEC_COMPANY_TICKERS_URL = "https://www.sec.gov/files/company_tickers.json"
_SEC_SUBMISSIONS_URL = "https://data.sec.gov/submissions/CIK{cik}.json"
_SEC_COMPANYFACTS_URL = "https://data.sec.gov/api/xbrl/companyfacts/CIK{cik}.json"
_SEC_ARCHIVES_BASE = "https://www.sec.gov/Archives/edgar/data"
_SEC_CACHE_REFRESH_DAYS = 1
_SEC_USER_AGENT_ENV = "SEC_API_USER_AGENT"

_US_EXCHANGE_SUFFIXES = sec_xbrl_core.US_EXCHANGE_SUFFIXES
_FILING_PRIORITY_KEYWORDS = SEC_FILING_PRIORITY_KEYWORDS


class SecDirectEgressDisabled(RuntimeError):
    """TradingAgents cannot contact SEC outside the context-service gate."""

_SEC_STATEMENT_LINE_ITEMS = sec_xbrl_core.SEC_STATEMENT_LINE_ITEMS


def _sec_headers() -> dict[str, str]:
    user_agent = os.getenv(_SEC_USER_AGENT_ENV, "").strip() or (
        "TradingAgents/0.2.5 research support (codex-no-reply@example.com)"
    )
    return {
        "User-Agent": user_agent,
        "Accept-Encoding": "gzip, deflate",
        "Accept": "application/json, text/html;q=0.9, */*;q=0.8",
    }


def _cache_path() -> Path:
    return _atomic_cache_path(
        Path(get_config()["data_cache_dir"]) / "sec",
        "company_tickers.json",
    )


def _is_cache_stale(
    path: Path, *, refresh_days: int = _SEC_CACHE_REFRESH_DAYS
) -> bool:
    return _atomic_is_cache_stale(path, refresh_days=refresh_days)


def _load_cached_company_tickers() -> dict[str, dict[str, Any]]:
    return _load_cached_json(_cache_path(), default={})


def _save_cached_company_tickers(data: dict[str, dict[str, Any]]) -> None:
    _save_cached_json(_cache_path(), data, ensure_ascii=True)


def _request_json(url: str) -> dict[str, Any]:
    _ = url
    raise SecDirectEgressDisabled(
        "direct SEC egress is disabled; use the pre-fetched context-service bundle"
    )


def _request_text(url: str) -> str:
    _ = url
    raise SecDirectEgressDisabled(
        "direct SEC egress is disabled; use the pre-fetched context-service bundle"
    )


def _fiscal_period_rank(value: str) -> int:
    return sec_xbrl_core.fiscal_period_rank(value)


def _companyfacts_rows(
    payload: dict[str, Any],
    concept_names: Iterable[str],
) -> list[dict[str, Any]]:
    return sec_xbrl_core.companyfacts_rows(payload, concept_names)


def _parse_date(raw: str) -> datetime | None:
    return parse_ymd_datetime(raw)


def _fact_sort_key(row: dict[str, Any]) -> tuple[Any, ...]:
    return sec_xbrl_core.fact_sort_key(
        row,
        parse_date=_parse_date,
        period_rank=_fiscal_period_rank,
    )


def _select_filing_fact_row(
    rows: list[dict[str, Any]],
    filing: dict[str, Any],
    curr_date: str | None = None,
) -> dict[str, Any] | None:
    return sec_xbrl_core.select_filing_fact_row(
        rows,
        filing,
        curr_date,
        parse_date=_parse_date,
        sort_key=_fact_sort_key,
    )


def _select_previous_fact_row(
    rows: list[dict[str, Any]],
    current_row: dict[str, Any],
) -> dict[str, Any] | None:
    return sec_xbrl_core.select_previous_fact_row(
        rows,
        current_row,
        parse_date=_parse_date,
        sort_key=_fact_sort_key,
    )


def _format_fact_value(value: Any, unit: str) -> str:
    return sec_xbrl_core.format_fact_value(value, unit)


def _ensure_company_ticker_map(*, force_refresh: bool = False) -> dict[str, dict[str, Any]]:
    path = _cache_path()
    cached = _load_cached_company_tickers()
    if cached and not force_refresh and not _is_cache_stale(path):
        return cached

    try:
        payload = _request_json(_SEC_COMPANY_TICKERS_URL)
    except Exception as exc:
        if cached:
            logger.warning("SEC ticker-map refresh failed; using cache: %s", exc)
            return cached
        logger.warning("SEC ticker-map refresh failed without cache: %s", exc)
        return {}

    mapping = sec_xbrl_core.parse_company_ticker_map(payload)

    if mapping:
        _save_cached_company_tickers(mapping)
    return mapping or cached


def _normalize_us_ticker(ticker: str) -> str:
    return sec_xbrl_core.normalize_us_ticker(ticker)


def _resolve_company_meta(ticker: str) -> dict[str, Any] | None:
    return _ensure_company_ticker_map().get(_normalize_us_ticker(ticker))


def _recent_filing_rows(submissions_payload: dict[str, Any]) -> list[dict[str, Any]]:
    return sec_xbrl_core.recent_filing_rows(submissions_payload)


def _find_latest_filing(
    ticker: str,
    form_prefixes: Iterable[str],
    curr_date: str | None = None,
) -> dict[str, Any] | None:
    company_meta = _resolve_company_meta(ticker)
    if not company_meta:
        return None
    try:
        payload = _request_json(_SEC_SUBMISSIONS_URL.format(cik=company_meta["cik"]))
    except Exception as exc:
        logger.warning("SEC submissions fetch failed for %s: %s", ticker, exc)
        return None
    return sec_xbrl_core.find_latest_filing(
        payload,
        form_prefixes,
        company_meta,
        curr_date,
        parse_date=_parse_date,
    )


def _filing_document_url(filing_row: dict[str, Any]) -> str | None:
    path = sec_xbrl_core.filing_document_path(filing_row)
    if not path:
        return None
    return f"{_SEC_ARCHIVES_BASE}/{path}"


def _clean_text(text: str) -> str:
    return sec_xbrl_core.clean_sec_text(text)


def _looks_like_heading(text: str, tag_name: str) -> bool:
    return looks_like_sec_heading(
        text,
        tag_name,
        include_disclosure_markers=False,
        uppercase_heading_only=True,
    )


def _ordered_blocks_from_html(html_text: str) -> list[dict[str, str]]:
    return sec_xbrl_core.ordered_blocks_from_html(
        html_text,
        parser="lxml",
        decompose_tags=("script", "style", "ix:header", "noscript"),
        block_tags=("h1", "h2", "h3", "h4", "h5", "h6", "p", "div", "td", "li"),
        min_text_length=0,
        max_heading_length=180,
        min_paragraph_length=40,
        max_paragraph_length=1800,
        dedupe=True,
        include_disclosure_markers=False,
        uppercase_heading_only=True,
        heading_predicate=_looks_like_heading,
        clean_text=_clean_text,
    )


def _is_note_heading(text: str) -> bool:
    return is_sec_note_heading(text, include_topics=True)


def _is_stop_heading(text: str) -> bool:
    return is_sec_stop_heading(
        text,
        include_item_and_md=False,
        include_signatures_and_exhibits=True,
    )


def _score_paragraph(text: str, heading: str = "") -> int:
    return score_sec_paragraph(
        text,
        heading,
        keyword_weight=3,
        number_token_bonus=1,
        long_threshold=180,
        long_inclusive=True,
        long_bonus=2,
        digit_bonus=0,
        qualitative_bonus=2,
    )


def _extract_note_sections(blocks: list[dict[str, str]]) -> dict[str, list[str]]:
    return extract_sec_note_sections(
        blocks,
        is_note_heading=_is_note_heading,
        is_stop_heading=_is_stop_heading,
        score_paragraph=_score_paragraph,
    )


def get_latest_sec_filing_body(
    ticker: str,
    curr_date: str | None = None,
    *,
    form_types: Iterable[str] = ("10-Q", "10-K", "8-K"),
    max_headings: int = 12,
    max_paragraphs: int = 18,
) -> str:
    filing = _find_latest_filing(ticker, form_types, curr_date)
    if not filing:
        return f"<SEC filing body unavailable: no recent {'/'.join(form_types)} filing found for {ticker}>"

    document_url = _filing_document_url(filing)
    if not document_url:
        return f"<SEC filing body unavailable: could not build filing URL for {ticker}>"

    try:
        filing_html = _request_text(document_url)
    except Exception as exc:
        logger.warning("SEC filing body download failed for %s: %s", ticker, exc)
        return f"<SEC filing body unavailable: {type(exc).__name__}>"

    return sec_xbrl_core.format_filing_body_snapshot(
        ticker,
        filing,
        document_url,
        filing_html,
        max_headings=max_headings,
        max_paragraphs=max_paragraphs,
        ordered_blocks_fn=_ordered_blocks_from_html,
        score_paragraph_fn=_score_paragraph,
    )


def get_latest_sec_10k_10q_note_sections(
    ticker: str,
    curr_date: str | None = None,
    *,
    max_sections: int = 12,
    max_paragraphs: int = 18,
) -> str:
    filing = _find_latest_filing(ticker, ("10-Q", "10-K"), curr_date)
    if not filing:
        return f"<SEC note-section analysis unavailable: no recent 10-Q/10-K filing found for {ticker}>"

    document_url = _filing_document_url(filing)
    if not document_url:
        return f"<SEC note-section analysis unavailable: could not build filing URL for {ticker}>"

    try:
        filing_html = _request_text(document_url)
    except Exception as exc:
        logger.warning("SEC filing note download failed for %s: %s", ticker, exc)
        return f"<SEC note-section analysis unavailable: {type(exc).__name__}>"

    rendered = sec_xbrl_core.format_note_section_analysis(
        ticker,
        filing,
        document_url,
        filing_html,
        max_sections=max_sections,
        max_paragraphs=max_paragraphs,
        ordered_blocks_fn=_ordered_blocks_from_html,
        extract_note_sections_fn=_extract_note_sections,
        score_paragraph_fn=_score_paragraph,
    )
    if rendered is None:
        return f"<SEC note-section analysis unavailable: no note-like sections detected in the latest filing for {ticker}>"
    return rendered


def get_financial_statement_details_sec(
    ticker: str,
    curr_date: str | None = None,
    *,
    max_lines_per_section: int = 12,
) -> str:
    company_meta = _resolve_company_meta(ticker)
    if not company_meta:
        return f"<SEC XBRL financial statements unavailable: no company mapping found for {ticker}>"

    filing = _find_latest_filing(ticker, ("10-Q", "10-K"), curr_date)
    if not filing:
        return f"<SEC XBRL financial statements unavailable: no recent 10-Q/10-K filing found for {ticker}>"

    companyfacts_url = _SEC_COMPANYFACTS_URL.format(cik=company_meta["cik"])
    try:
        companyfacts_payload = _request_json(companyfacts_url)
    except Exception as exc:
        logger.warning("SEC companyfacts download failed for %s: %s", ticker, exc)
        return f"<SEC XBRL financial statements unavailable: {type(exc).__name__}>"

    rendered = sec_xbrl_core.format_financial_statement_details(
        ticker,
        company_meta,
        filing,
        companyfacts_payload,
        curr_date=curr_date,
        max_lines_per_section=max_lines_per_section,
        source_url=companyfacts_url,
        statement_line_items=_SEC_STATEMENT_LINE_ITEMS,
        companyfacts_rows_fn=_companyfacts_rows,
        select_filing_fact_row_fn=_select_filing_fact_row,
        select_previous_fact_row_fn=_select_previous_fact_row,
        format_fact_value_fn=_format_fact_value,
    )
    if rendered is None:
        return f"<SEC XBRL financial statements unavailable: no matched statement concepts found for {ticker}>"
    return rendered
