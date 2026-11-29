from __future__ import annotations

import re
from datetime import datetime, timedelta
from typing import Any, Callable

from .common import merge_markdown_blocks
from .report_entry_enrichment import KR_REPORT_ENTRY_SPEC, enrich_report_entries

_KR_NUMERIC_CODE_RE = re.compile(r"^\d{6}$")
_KR_KIS_PREFIXED_CODE_RE = re.compile(r"^A(\d{6})$")

from .bundle_builder import (
    build_bundle_status,
    build_panel_sources,
    resolve_scope_groups,
)


def _enrich_kr_report_entries(
    panel: dict[str, Any],
    *,
    normalized_ticker: str,
    default_company_name: str = "",
) -> dict[str, Any]:
    return enrich_report_entries(
        panel, normalized_ticker=normalized_ticker, spec=KR_REPORT_ENTRY_SPEC,
        default_company_name=default_company_name,
    )


def _derive_kr_company_name(
    *,
    normalized_ticker: str,
    analysis_date: str,
    company_overview_panel: dict[str, Any] | None = None,
    overview_fetcher: Callable[[str, str], str],
    panel_builder: Callable[..., dict[str, Any]],
    placeholder_checker: Callable[[str | None], bool],
    company_query_resolver: Callable[[str], str],
) -> str:
    panel_meta = (
        company_overview_panel.get("meta", {})
        if isinstance(company_overview_panel, dict) and isinstance(company_overview_panel.get("meta"), dict)
        else {}
    )
    company_profile = panel_meta.get("company_profile", {}) if isinstance(panel_meta, dict) else {}
    if isinstance(company_profile, dict):
        name = str(company_profile.get("name") or company_profile.get("ticker") or "").strip()
        if name:
            return name
    key_facts = panel_meta.get("key_facts", []) if isinstance(panel_meta, dict) else []
    if isinstance(key_facts, list):
        for fact in key_facts:
            if not isinstance(fact, dict):
                continue
            label = str(fact.get("label") or "").strip().lower()
            if label == "corporation name":
                value = str(fact.get("value") or "").strip()
                if value:
                    return value

    try:
        overview_markdown = overview_fetcher(normalized_ticker, analysis_date)
    except Exception:
        overview_markdown = ""
    if overview_markdown and not placeholder_checker(overview_markdown):
        overview_meta = panel_builder(
            "종목 개요",
            overview_markdown,
            kind="company_overview",
        ).get("meta", {})
        if isinstance(overview_meta, dict):
            fallback_profile = overview_meta.get("company_profile", {})
            if isinstance(fallback_profile, dict):
                fallback_name = str(fallback_profile.get("name") or fallback_profile.get("ticker") or "").strip()
                if fallback_name:
                    return fallback_name
            fallback_facts = overview_meta.get("key_facts", [])
            if isinstance(fallback_facts, list):
                for fact in fallback_facts:
                    if not isinstance(fact, dict):
                        continue
                    label = str(fact.get("label") or "").strip().lower()
                    if label == "corporation name":
                        value = str(fact.get("value") or "").strip()
                        if value:
                            return value

    try:
        company_query = company_query_resolver(normalized_ticker)
    except Exception:
        company_query = ""
    return str(company_query or normalized_ticker).strip()


def _seven_days_back(analysis_date: str) -> str:
    return (datetime.strptime(analysis_date, "%Y-%m-%d") - timedelta(days=7)).strftime("%Y-%m-%d")


def _resolve_company_query(
    ticker: str,
    *,
    yf_retry_fn: Callable[[Callable[[], Any]], Any],
) -> str:
    import yfinance as yf

    try:
        info = yf_retry_fn(lambda: yf.Ticker(ticker).info)
    except Exception:
        return ticker
    for key in ("shortName", "longName", "displayName"):
        value = info.get(key)
        if value:
            return str(value)
    return ticker


def _normalize_kr_context_ticker(
    ticker: str,
    analysis_date: str,
    *,
    ticker_resolver: Callable[[str, str], str],
) -> str:
    normalized = (ticker or "").strip().upper()
    if not normalized:
        return normalized
    prefixed_match = _KR_KIS_PREFIXED_CODE_RE.fullmatch(normalized)
    if prefixed_match:
        normalized = prefixed_match.group(1)
    resolved = ticker_resolver(normalized, analysis_date)
    if resolved.endswith((".KS", ".KQ")):
        return resolved
    # KRX 해석 실패 — 시장을 코스피로 짐작해 접미사를 붙이지 않는다(미확인).
    return normalized


def _resolve_scope_groups(scope: str) -> set[str]:
    return resolve_scope_groups(scope)


def _build_kr_markdown_blocks(
    *,
    company_overview_block: str,
    listing_info_block: str,
    official_disclosures_block: str,
    official_report_body_block: str,
    official_note_sections_block: str,
    thinkpool_signal_block: str,
    broker_reports_block: str,
    earnings_call_block: str,
    official_financial_statement_block: str,
    naver_discussion_block: str,
    thinkpool_discussion_block: str,
    toss_community_block: str,
) -> dict[str, str]:
    return {
        "filings_markdown": merge_markdown_blocks(
            official_disclosures_block,
            official_report_body_block,
            official_note_sections_block,
        ),
        "reports_markdown": merge_markdown_blocks(
            thinkpool_signal_block,
            broker_reports_block,
            earnings_call_block,
        ),
        "overview_markdown": merge_markdown_blocks(
            company_overview_block,
            listing_info_block,
        ),
        "financials_markdown": official_financial_statement_block,
        "community_markdown": merge_markdown_blocks(
            naver_discussion_block,
            thinkpool_discussion_block,
            toss_community_block,
        ),
    }


def _build_kr_status_bundle(
    *,
    included_groups: set[str],
    task_errors: dict[str, Exception],
    company_overview_block: str,
    listing_info_block: str,
    domestic_media_block: str,
    global_wire_news_block: str,
    policy_feed_block: str,
    insider_activity_block: str,
    thinkpool_signal_block: str,
    naver_discussion_block: str,
    thinkpool_discussion_block: str,
    toss_community_block: str,
    filings_markdown: str,
    financials_markdown: str,
    reports_markdown: str,
    market_snapshot_block: str,
    short_loan_block: str,
    market_microstructure_block: str,
    index_context_block: str,
) -> tuple[str, dict[str, str]]:
    return build_bundle_status(
        included_groups=included_groups, task_errors=task_errors,
        group_blocks={
            'overview': [company_overview_block, listing_info_block],
            'news': [domestic_media_block, global_wire_news_block, policy_feed_block, insider_activity_block, thinkpool_signal_block],
            'community': [naver_discussion_block, thinkpool_discussion_block, toss_community_block],
            'official': [filings_markdown],
            'financials': [financials_markdown],
            'reports': [reports_markdown],
            'market': [market_snapshot_block, short_loan_block, market_microstructure_block, index_context_block],
        },
        group_tasks={
            'overview': {'company_overview', 'listing_info'},
            'news': {'policy_feed', 'thinkpool_signal', 'domestic_media', 'insider_activity', 'global_wire_news'},
            'community': {'toss_community', 'naver_discussion', 'thinkpool_discussion'},
            'official': {'official_disclosures', 'official_note_sections', 'official_report_body'},
            'financials': {'financial_statements'},
            'reports': {'thinkpool_signal', 'broker_reports', 'earnings_call'},
            'market': {'market_snapshot', 'market_microstructure', 'index_context', 'short_loan_summary'},
        },
    )


def _build_kr_panel_sources(
    *,
    generated_at: str,
    cache_ttl_seconds: int,
    company_overview_block: str,
    listing_info_block: str,
    official_financial_statement_block: str,
    thinkpool_signal_block: str,
    broker_reports_block: str,
    earnings_call_block: str,
    official_disclosures_block: str,
    official_report_body_block: str,
    official_note_sections_block: str,
    domestic_media_block: str,
    global_wire_news_block: str,
    policy_feed_block: str,
    insider_activity_block: str,
    naver_discussion_block: str,
    thinkpool_discussion_block: str,
    toss_community_block: str,
) -> dict[str, list[dict[str, Any]]]:
    return build_panel_sources(
        generated_at=generated_at, cache_ttl_seconds=cache_ttl_seconds,
        sources={
            'company_overview': [
                ('OpenDART 회사개요', company_overview_block, 'High', 'Low', 'High'),
                ('KRX 상장정보', listing_info_block, 'High', 'Low', 'High'),
            ],
            'financials': [
                ('OpenDART 재무제표', official_financial_statement_block, 'High', 'Low', 'High'),
            ],
            'broker_reports': [
                ('ThinkPool 구조화 시그널', thinkpool_signal_block, 'Medium', 'Medium', 'High'),
                ('Naver 증권사 리포트', broker_reports_block, 'Medium', 'Low', 'High'),
                ('OpenDART 경영진 코멘터리 대체', earnings_call_block, 'High', 'Low', 'High'),
            ],
            'official_filings': [
                ('OpenDART 공시', official_disclosures_block, 'High', 'Low', 'High'),
                ('OpenDART 본문', official_report_body_block, 'High', 'Low', 'High'),
                ('OpenDART 주석', official_note_sections_block, 'High', 'Low', 'High'),
            ],
            'headlines': [
                ('Naver 금융 뉴스', domestic_media_block, 'High', 'Low', 'High'),
                ('해외 와이어 (Yahoo Finance)', global_wire_news_block, 'High', 'Medium', 'High'),
                ('정책 피드', policy_feed_block, 'High', 'Low', 'Medium'),
                ('OpenDART 내부자/공시 보강', insider_activity_block, 'High', 'Low', 'Medium'),
                ('ThinkPool 구조화 시그널', thinkpool_signal_block, 'Medium', 'Medium', 'High'),
            ],
            'community': [
                ('Naver 종토방', naver_discussion_block, 'Medium', 'High', 'High'),
                ('ThinkPool 토론', thinkpool_discussion_block, 'Medium', 'Medium', 'High'),
                ('Toss 커뮤니티', toss_community_block, 'Low', 'High', 'Medium'),
            ],
        },
    )
