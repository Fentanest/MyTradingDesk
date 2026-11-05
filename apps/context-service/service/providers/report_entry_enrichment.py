"""Enrich normalized report rows using source-specific labels and match inputs."""
from __future__ import annotations

from dataclasses import dataclass
from typing import Any


@dataclass(frozen=True)
class ReportEntrySpec:
    # Ordered (source, field, substring) matches; an empty substring means present.
    source_matches: tuple[tuple[str, str, str], ...]
    trailing_source: str
    body_title_terms: tuple[str, ...]
    trailing_titles: tuple[str, ...]
    replace_ticker_company: bool = False
    empty_brokers: tuple[str, ...] = ()


KR_REPORT_ENTRY_SPEC = ReportEntrySpec(
    source_matches=(
        ("Naver 증권사 리포트", "link", "stock.pstatic.net/stock-research/company/"),
        ("Naver 증권사 리포트", "broker", ""),
        ("ThinkPool 구조화 시그널", "link_lower", "thinkpool"),
        ("ThinkPool 구조화 시그널", "title_lower", "thinkpool"),
    ),
    trailing_source="OpenDART 본문",
    body_title_terms=("periodic-report body", "report body snapshot"),
    trailing_titles=("Headings discovered", "Body excerpts"),
    replace_ticker_company=True,
)
US_REPORT_ENTRY_SPEC = ReportEntrySpec(
    source_matches=(
        ("브로커 코멘터리 다이제스트", "title_lower", "broker"),
        ("브로커 코멘터리 다이제스트", "title_lower", "recommendation"),
        ("브로커 코멘터리 다이제스트", "title_lower", "rating"),
        ("브로커 코멘터리 다이제스트", "broker", ""),
    ),
    trailing_source="SEC 공시 본문",
    body_title_terms=("official sec filing body", "sec filing body"),
    trailing_titles=("Headings discovered", "Prioritized body paragraphs", "Body excerpts"),
    empty_brokers=("none", "null", "nan"),
)


def enrich_report_entries(
    panel: dict[str, Any],
    *,
    normalized_ticker: str,
    spec: ReportEntrySpec,
    default_company_name: str = "",
) -> dict[str, Any]:
    meta = panel.get("meta")
    if not isinstance(meta, dict) or not isinstance(meta.get("report_entries"), list):
        return panel

    enriched: list[Any] = []
    trailing_context: dict[str, str] = {}
    for raw_entry in meta["report_entries"]:
        if not isinstance(raw_entry, dict):
            enriched.append(raw_entry)
            continue
        entry = dict(raw_entry)
        fields = {key: str(entry.get(key) or "").strip() for key in (
            "title", "link", "company", "source", "broker", "published_at",
        )}
        fields["title_lower"] = fields["title"].lower()
        fields["link_lower"] = fields["link"].lower()
        if fields["broker"].lower() in spec.empty_brokers:
            fields["broker"] = entry["broker"] = ""

        if not fields["company"] or (
            spec.replace_ticker_company and fields["company"].upper() == normalized_ticker.upper()
        ):
            entry["company"] = default_company_name or normalized_ticker
        if not fields["source"]:
            for source, field, term in spec.source_matches:
                if fields[field] and term in fields[field]:
                    entry["source"] = source
                    break
            else:
                if fields["title"] in spec.trailing_titles and trailing_context.get("source"):
                    entry["source"] = trailing_context["source"]
        if (not fields["published_at"] and fields["title"] in spec.trailing_titles
                and trailing_context.get("published_at")):
            entry["published_at"] = trailing_context["published_at"]

        source = str(entry.get("source") or "").strip()
        if source == spec.trailing_source or any(
            term in fields["title_lower"] for term in spec.body_title_terms
        ):
            trailing_context = {
                "source": source or spec.trailing_source,
                "published_at": str(entry.get("published_at") or "").strip(),
            }
        enriched.append(entry)

    meta["report_entries"] = enriched
    return panel
