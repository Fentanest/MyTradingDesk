from __future__ import annotations

from datetime import datetime, timedelta
import re
from typing import Any, Callable

from .common import build_source_descriptor, derive_aggregate_status, derive_group_status, merge_markdown_blocks


_KR_NUMERIC_CODE_RE = re.compile(r"^\d{6}$")
_KR_KIS_PREFIXED_CODE_RE = re.compile(r"^A(\d{6})$")

_KR_SCOPE_GROUPS: dict[str, set[str]] = {
    "bundle": {
        "overview",
        "news",
        "community",
        "official",
        "financials",
        "reports",
        "market",
    },
    "company_overview": {"overview"},
    "headlines": {"news"},
    "community": {"community"},
    "official": {"official"},
    "financials": {"financials"},
    "reports": {"reports"},
    "market": {"market"},
    "sentiment": {"news", "community", "official"},
    "news": {"news", "official", "reports"},
    "fundamentals": {"overview", "financials", "official", "reports"},
    "info": {"overview", "financials", "official", "reports"},
}


def _enrich_kr_report_entries(
    panel: dict[str, Any],
    *,
    normalized_ticker: str,
    default_company_name: str = "",
) -> dict[str, Any]:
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
        link = str(entry.get("link") or "").strip()
        company = str(entry.get("company") or "").strip()
        source = str(entry.get("source") or "").strip()
        broker = str(entry.get("broker") or "").strip()
        published_at = str(entry.get("published_at") or "").strip()

        if not company or company.upper() == normalized_ticker.upper():
            entry["company"] = default_company_name or normalized_ticker
        if not source:
            if "stock.pstatic.net/stock-research/company/" in link or broker:
                entry["source"] = "Naver 증권사 리포트"
            elif "thinkpool" in link.lower() or "thinkpool" in title.lower():
                entry["source"] = "ThinkPool 구조화 시그널"
            elif title in {"Headings discovered", "Body excerpts"} and trailing_report_context.get("source"):
                entry["source"] = trailing_report_context["source"]
        if not published_at and title in {"Headings discovered", "Body excerpts"} and trailing_report_context.get("published_at"):
            entry["published_at"] = trailing_report_context["published_at"]

        resolved_source = str(entry.get("source") or "").strip()
        resolved_published_at = str(entry.get("published_at") or "").strip()
        lowered_title = title.lower()
        if (
            resolved_source == "OpenDART 본문"
            or "periodic-report body" in lowered_title
            or "report body snapshot" in lowered_title
        ):
            trailing_report_context = {
                "source": resolved_source or "OpenDART 본문",
                "published_at": resolved_published_at,
            }
        enriched.append(entry)

    meta["report_entries"] = enriched
    panel["meta"] = meta
    return panel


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
    if _KR_NUMERIC_CODE_RE.fullmatch(normalized):
        return f"{normalized}.KS"
    return normalized


def _resolve_scope_groups(scope: str) -> set[str]:
    return _KR_SCOPE_GROUPS.get(scope, _KR_SCOPE_GROUPS["bundle"])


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
    overview_status = derive_group_status(
        [company_overview_block, listing_info_block],
        had_error=bool({"company_overview", "listing_info"} & task_errors.keys()),
    )
    source_status = {
        "overview": overview_status,
        "news": derive_group_status(
            [
                domestic_media_block,
                global_wire_news_block,
                policy_feed_block,
                insider_activity_block,
                thinkpool_signal_block,
            ],
            had_error=bool(
                {"domestic_media", "global_wire_news", "policy_feed", "insider_activity", "thinkpool_signal"}
                & task_errors.keys()
            ),
        ),
        "community": derive_group_status(
            [naver_discussion_block, thinkpool_discussion_block, toss_community_block],
            had_error=bool({"naver_discussion", "thinkpool_discussion", "toss_community"} & task_errors.keys()),
        ),
        "official": derive_group_status(
            [filings_markdown],
            had_error=bool({"official_disclosures", "official_report_body", "official_note_sections"} & task_errors.keys()),
        ),
        "financials": derive_group_status(
            [financials_markdown],
            had_error="financial_statements" in task_errors,
        ),
        "reports": derive_group_status(
            [reports_markdown],
            had_error=bool({"thinkpool_signal", "broker_reports", "earnings_call"} & task_errors.keys()),
        ),
        "market": derive_group_status(
            [market_snapshot_block, short_loan_block, market_microstructure_block, index_context_block],
            had_error=bool(
                {"market_snapshot", "market_microstructure", "short_loan_summary", "index_context"}
                & task_errors.keys()
            ),
        ),
    }
    included_statuses = [source_status[group_name] for group_name in included_groups if group_name in source_status]
    bundle_status = derive_aggregate_status(included_statuses or [overview_status])
    return bundle_status, source_status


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
    return {
        "company_overview": [
            build_source_descriptor(
                "OpenDART 회사개요",
                company_overview_block,
                reliability_tier="High",
                noise_level="Low",
                market_relevance="High",
                last_refresh_at=generated_at,
                cache_ttl_seconds=cache_ttl_seconds,
            ),
            build_source_descriptor(
                "KRX 상장정보",
                listing_info_block,
                reliability_tier="High",
                noise_level="Low",
                market_relevance="High",
                last_refresh_at=generated_at,
                cache_ttl_seconds=cache_ttl_seconds,
            ),
        ],
        "financials": [
            build_source_descriptor(
                "OpenDART 재무제표",
                official_financial_statement_block,
                reliability_tier="High",
                noise_level="Low",
                market_relevance="High",
                last_refresh_at=generated_at,
                cache_ttl_seconds=cache_ttl_seconds,
            ),
        ],
        "broker_reports": [
            build_source_descriptor(
                "ThinkPool 구조화 시그널",
                thinkpool_signal_block,
                reliability_tier="Medium",
                noise_level="Medium",
                market_relevance="High",
                last_refresh_at=generated_at,
                cache_ttl_seconds=cache_ttl_seconds,
            ),
            build_source_descriptor(
                "Naver 증권사 리포트",
                broker_reports_block,
                reliability_tier="Medium",
                noise_level="Low",
                market_relevance="High",
                last_refresh_at=generated_at,
                cache_ttl_seconds=cache_ttl_seconds,
            ),
            build_source_descriptor(
                "OpenDART 경영진 코멘터리 대체",
                earnings_call_block,
                reliability_tier="High",
                noise_level="Low",
                market_relevance="High",
                last_refresh_at=generated_at,
                cache_ttl_seconds=cache_ttl_seconds,
            ),
        ],
        "official_filings": [
            build_source_descriptor(
                "OpenDART 공시",
                official_disclosures_block,
                reliability_tier="High",
                noise_level="Low",
                market_relevance="High",
                last_refresh_at=generated_at,
                cache_ttl_seconds=cache_ttl_seconds,
            ),
            build_source_descriptor(
                "OpenDART 본문",
                official_report_body_block,
                reliability_tier="High",
                noise_level="Low",
                market_relevance="High",
                last_refresh_at=generated_at,
                cache_ttl_seconds=cache_ttl_seconds,
            ),
            build_source_descriptor(
                "OpenDART 주석",
                official_note_sections_block,
                reliability_tier="High",
                noise_level="Low",
                market_relevance="High",
                last_refresh_at=generated_at,
                cache_ttl_seconds=cache_ttl_seconds,
            ),
        ],
        "headlines": [
            build_source_descriptor(
                "Naver 금융 뉴스",
                domestic_media_block,
                reliability_tier="High",
                noise_level="Low",
                market_relevance="High",
                last_refresh_at=generated_at,
                cache_ttl_seconds=cache_ttl_seconds,
            ),
            build_source_descriptor(
                "해외 와이어 (Yahoo Finance)",
                global_wire_news_block,
                reliability_tier="High",
                noise_level="Medium",
                market_relevance="High",
                last_refresh_at=generated_at,
                cache_ttl_seconds=cache_ttl_seconds,
            ),
            build_source_descriptor(
                "정책 피드",
                policy_feed_block,
                reliability_tier="High",
                noise_level="Low",
                market_relevance="Medium",
                last_refresh_at=generated_at,
                cache_ttl_seconds=cache_ttl_seconds,
            ),
            build_source_descriptor(
                "OpenDART 내부자/공시 보강",
                insider_activity_block,
                reliability_tier="High",
                noise_level="Low",
                market_relevance="Medium",
                last_refresh_at=generated_at,
                cache_ttl_seconds=cache_ttl_seconds,
            ),
            build_source_descriptor(
                "ThinkPool 구조화 시그널",
                thinkpool_signal_block,
                reliability_tier="Medium",
                noise_level="Medium",
                market_relevance="High",
                last_refresh_at=generated_at,
                cache_ttl_seconds=cache_ttl_seconds,
            ),
        ],
        "community": [
            build_source_descriptor(
                "Naver 종토방",
                naver_discussion_block,
                reliability_tier="Medium",
                noise_level="High",
                market_relevance="High",
                last_refresh_at=generated_at,
                cache_ttl_seconds=cache_ttl_seconds,
            ),
            build_source_descriptor(
                "ThinkPool 토론",
                thinkpool_discussion_block,
                reliability_tier="Medium",
                noise_level="Medium",
                market_relevance="High",
                last_refresh_at=generated_at,
                cache_ttl_seconds=cache_ttl_seconds,
            ),
            build_source_descriptor(
                "Toss 커뮤니티",
                toss_community_block,
                reliability_tier="Low",
                noise_level="High",
                market_relevance="Medium",
                last_refresh_at=generated_at,
                cache_ttl_seconds=cache_ttl_seconds,
            ),
        ],
    }
