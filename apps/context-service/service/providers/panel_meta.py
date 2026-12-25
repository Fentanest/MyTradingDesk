from __future__ import annotations

import re
from typing import Any

from .panel_meta_content import extract_community_entries, extract_headline_entries
from .panel_meta_financials import (
    extract_statement_format,
    extract_statement_groups,
    extract_statement_metrics,
)


def build_panel_meta(
    markdown: str,
    sections: list[dict[str, Any]],
    *,
    kind: str = "",
) -> dict[str, Any]:
    from .panel_meta_reports import extract_filing_entries, extract_report_entries

    paragraphs = [
        paragraph
        for section in sections
        for paragraph in section.get("paragraphs", [])
        if paragraph
    ]
    items = [
        item
        for section in sections
        for item in section.get("items", [])
        if item
    ]
    key_facts = extract_panel_facts(sections)
    summary = select_panel_summary(markdown, sections, paragraphs, items)

    company_profile = extract_company_profile(key_facts) if kind == "company_overview" else {}
    if kind == "company_overview":
        summary = select_company_overview_summary(summary, company_profile)
    summary = summary[:180]
    highlights = select_panel_highlights(items, paragraphs)
    community_entries = extract_community_entries(markdown, sections) if kind == "community" else []
    item_count = len(items)
    if kind == "community" and community_entries:
        item_count = len(community_entries)

    return {
        "summary": summary,
        "highlights": highlights,
        "section_count": len(sections),
        "paragraph_count": len(paragraphs),
        "item_count": item_count,
        "fact_count": len(key_facts),
        "key_facts": key_facts,
        "company_profile": company_profile,
        "statement_format": extract_statement_format(markdown, sections)
        if kind == "financials"
        else {},
        "statement_metrics": extract_statement_metrics(sections) if kind == "financials" else [],
        "statement_groups": extract_statement_groups(markdown, sections) if kind == "financials" else [],
        "report_entries": extract_report_entries(sections) if kind == "broker_reports" else [],
        "filing_entries": extract_filing_entries(sections) if kind == "official_filings" else [],
        "headline_entries": extract_headline_entries(sections) if kind == "headlines" else [],
        "community_entries": community_entries,
    }


def _clean_panel_candidate(value: str) -> str:
    return value.strip().strip("#").strip()


def _is_meaningful_panel_candidate(value: str) -> bool:
    normalized = _clean_panel_candidate(value)
    if not normalized:
        return False
    if normalized.lower().startswith("link:"):
        return False
    lowered = normalized.lower()
    if lowered.startswith("official opendart ") or lowered.startswith("data retrieved on:"):
        return False
    if lowered.startswith("opendart detailed financial statements for "):
        return False
    if re.fullmatch(r"[\d\s.,/%()-]+", normalized):
        return False
    return True


def select_panel_summary(
    markdown: str,
    sections: list[dict[str, Any]],
    paragraphs: list[str],
    items: list[str],
) -> str:
    first_section_title = ""
    for section in sections:
        title = str(section.get("title") or "").strip()
        if title and title != "요약" and _is_meaningful_panel_candidate(title):
            first_section_title = _clean_panel_candidate(title)
            break

    for paragraph in paragraphs:
        if _is_meaningful_panel_candidate(paragraph):
            candidate = _clean_panel_candidate(paragraph)
            if first_section_title and re.match(r"^\d+[.)]?\s", candidate):
                return first_section_title
            return candidate

    for item in items:
        if _is_meaningful_panel_candidate(item):
            candidate = _clean_panel_candidate(item)
            if first_section_title and re.match(r"^\d+[.)]?\s", candidate):
                return first_section_title
            return candidate

    if first_section_title:
        return first_section_title

    for paragraph in paragraphs:
        normalized = _clean_panel_candidate(paragraph)
        if normalized:
            return normalized

    for item in items:
        normalized = _clean_panel_candidate(item)
        if normalized:
            return normalized

    if markdown:
        return _clean_panel_candidate(markdown.splitlines()[0].strip())

    return ""


def select_panel_highlights(items: list[str], paragraphs: list[str]) -> list[str]:
    meaningful_items = [
        _clean_panel_candidate(item)
        for item in items
        if _is_meaningful_panel_candidate(item)
    ]
    if meaningful_items:
        return meaningful_items[:3]

    meaningful_paragraphs = [
        _clean_panel_candidate(paragraph)
        for paragraph in paragraphs
        if _is_meaningful_panel_candidate(paragraph)
    ]
    if meaningful_paragraphs:
        return meaningful_paragraphs[:2]

    return [_clean_panel_candidate(item) for item in items[:3]] or [
        _clean_panel_candidate(paragraph) for paragraph in paragraphs[:2]
    ]


def extract_panel_facts(
    sections: list[dict[str, Any]],
    *,
    max_facts: int = 6,
) -> list[dict[str, str]]:
    facts: list[dict[str, str]] = []
    seen_labels: set[str] = set()

    def push_fact(label: str, value: str) -> None:
        normalized_label = label.strip().strip("#").strip()
        normalized_value = value.strip()
        if (
            not normalized_label
            or not normalized_value
            or normalized_label.lower() in seen_labels
            or len(facts) >= max_facts
        ):
            return
        seen_labels.add(normalized_label.lower())
        facts.append({"label": normalized_label, "value": normalized_value})

    for section in sections:
        for paragraph in section.get("paragraphs", []) or []:
            line = paragraph.strip()
            if not line or line.startswith("#"):
                continue
            if match := re.match(r"^(?P<label>[^:]{1,48}):\s*(?P<value>.+)$", line):
                push_fact(match.group("label"), match.group("value"))
        for item in section.get("items", []) or []:
            line = item.strip()
            if not line:
                continue
            if match := re.match(
                r"^(?P<section>[^:]{1,32}):\s*(?P<label>[^=]{1,48})=\s*(?P<value>.+)$",
                line,
            ):
                push_fact(match.group("label"), match.group("value"))
                continue
            if match := re.match(r"^(?P<label>[^:]{1,48}):\s*(?P<value>.+)$", line):
                push_fact(match.group("label"), match.group("value"))
        if len(facts) >= max_facts:
            break

    return facts


def extract_company_profile(key_facts: list[dict[str, str]]) -> dict[str, str]:
    mapped: dict[str, str] = {}
    label_aliases = {
        "corporation name": "name",
        "name": "name",
        "english name": "english_name",
        "stock code": "ticker",
        "ticker": "ticker",
        "sector": "sector",
        "industry": "industry",
        "market cap": "market_cap",
        "ceo": "ceo",
        "corporation class": "listing_class",
    }
    for fact in key_facts:
        label = str(fact.get("label") or "").strip().lower()
        key = label_aliases.get(label)
        value = str(fact.get("value") or "").strip()
        if key and value:
            mapped[key] = value
    return mapped


def select_company_overview_summary(summary: str, company_profile: dict[str, str]) -> str:
    candidate = (summary or "").strip()
    lowered_candidate = candidate.lower()
    if candidate and ":" not in candidate and not lowered_candidate.startswith("company fundamentals for "):
        return candidate

    name = company_profile.get("name") or company_profile.get("english_name") or ""
    sector = company_profile.get("sector") or ""
    industry = company_profile.get("industry") or ""
    ticker = company_profile.get("ticker") or ""

    fragments = [name]
    sector_fragment = " / ".join(part for part in (sector, industry) if part)
    if sector_fragment:
        fragments.append(sector_fragment)
    elif ticker:
        fragments.append(ticker)
    rendered = " · ".join(part for part in fragments if part)
    return rendered or candidate


def __getattr__(name: str):
    if name in ("extract_report_entries", "extract_filing_entries"):
        from . import panel_meta_reports

        return getattr(panel_meta_reports, name)
    raise AttributeError(f"module {__name__!r} has no attribute {name!r}")
