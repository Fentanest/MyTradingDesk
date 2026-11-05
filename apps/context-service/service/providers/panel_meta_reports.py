from __future__ import annotations

import re
from typing import Any


_REPORT_TITLE_FOR_TICKER_RE = re.compile(r"\bfor\s+([A-Z0-9._-]+)$")
_REPORT_BRACKET_DATE_RE = re.compile(r"^\[(\d{2}/\d{2})\]")
_REPORT_DAY_PREFIX_RE = re.compile(r"^(\d{1,2}일)\s+([^,]+),")
_REPORT_QUOTED_COMPANY_RE = re.compile(r"'([^']+)'")
_REPORT_ACTION_BROKER_RE = re.compile(
    r"^(?:(?:\d{4}-\d{2}-\d{2}(?: [0-9:]+)?|None)\s*:\s*)?([^|]+?)\s*\|\s*action=",
    re.IGNORECASE,
)
_REPORT_TRAILING_BROKER_RE = re.compile(r"\s-\s*([^,|]+?)(?:,\s*[A-Z][A-Z/ ]+)?$")
_REPORT_FIRM_FIELD_RE = re.compile(r"\bfirm=([^|]+)", re.IGNORECASE)
_REPORT_ISO_DATE_PREFIX_RE = re.compile(r"^(\d{4}-\d{2}-\d{2}(?: [0-9:]+)?)\s*:")
_REPORT_DOTTED_DATE_RE = re.compile(r"\b(\d{2,4}\.\d{2}\.\d{2})\b")
_BASIC_YYYYMMDD_RE = re.compile(r"^(\d{4})(\d{2})(\d{2})$")
_REPORT_DIAGNOSTIC_TITLES = {
    "Headings discovered",
    "Body excerpts",
    "Identified note headings",
    "Prioritized note paragraphs",
    "Prioritized body paragraphs",
    "Section coverage map",
}
_FILING_DIAGNOSTIC_TITLES = {
    "Headings discovered",
    "Body excerpts",
    "Identified note headings",
    "Prioritized note paragraphs",
    "Section coverage map",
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


def _parse_broker_action_line(
    line: str,
    *,
    fallback_link: str = "",
) -> dict[str, str] | None:
    def sanitize(value: str) -> str:
        normalized = str(value or "").strip()
        if normalized.lower() in {"none", "null", "nan", "-"}:
            return ""
        return normalized

    normalized = str(line or "").strip()
    if " | " not in normalized:
        return None
    parts = [part.strip() for part in normalized.split(" | ") if part.strip()]
    if len(parts) < 2:
        return None

    left = parts[0]
    published_at = ""
    broker = ""
    if ": " in left:
        prefix, broker_candidate = left.rsplit(": ", 1)
        if (
            prefix == "None"
            or _REPORT_ISO_DATE_PREFIX_RE.search(f"{prefix}:")
            or _REPORT_DOTTED_DATE_RE.search(prefix)
        ):
            published_at = "" if prefix == "None" else sanitize(prefix)
            broker = sanitize(broker_candidate)
        else:
            broker = sanitize(left)
    else:
        broker = sanitize(left)
    if broker.lower().startswith("firm="):
        broker = sanitize(broker.split("=", 1)[1])

    action = ""
    from_grade = ""
    to_grade = ""
    for part in parts[1:]:
        lowered = part.lower()
        if lowered.startswith("action="):
            action = sanitize(part.split("=", 1)[1])
            continue
        if "->" in part:
            before, after = part.split("->", 1)
            from_grade = sanitize(re.sub(r"^from=", "", before.strip(), flags=re.IGNORECASE))
            to_grade = sanitize(re.sub(r"^to=", "", after.strip(), flags=re.IGNORECASE))
            continue
        if lowered.startswith("from="):
            from_grade = sanitize(part.split("=", 1)[1])
            continue
        if lowered.startswith("to="):
            to_grade = sanitize(part.split("=", 1)[1])
            continue
    # Finnhub 추천 인원·실적 행도 "period=... | ..." 형식이다.
    # 구분자나 첫 열만으로 증권사 투자의견 변경을 만들어 내지 않는다.
    if not broker or not (action or from_grade or to_grade):
        return None
    return {
        "published_at": published_at,
        "broker": broker,
        "action": action,
        "from_grade": from_grade,
        "to_grade": to_grade,
        "link": fallback_link,
        "link_label": "분석 페이지" if fallback_link else "",
    }


def _extract_broker_action_entries(
    lines: list[str],
    *,
    fallback_link: str = "",
) -> list[dict[str, str]]:
    entries: list[dict[str, str]] = []
    for line in lines:
        parsed = _parse_broker_action_line(line, fallback_link=fallback_link)
        if parsed is None:
            continue
        entries.append(parsed)
    return entries[:8]


def _section_meaningful_paragraphs(section: dict[str, Any]) -> list[str]:
    return [
        _clean_panel_candidate(paragraph)
        for paragraph in (section.get("paragraphs") or [])
        if _is_meaningful_panel_candidate(str(paragraph or ""))
    ]


def _section_meaningful_items(section: dict[str, Any]) -> list[str]:
    cleaned: list[str] = []
    for item in section.get("items", []) or []:
        normalized = _clean_panel_candidate(str(item or ""))
        lowered = normalized.lower()
        if (
            not normalized
            or lowered.startswith("link:")
            or lowered.startswith("source:")
            or lowered.startswith("published:")
        ):
            continue
        cleaned.append(normalized)
    return cleaned


def extract_report_entries(sections: list[dict[str, Any]]) -> list[dict[str, Any]]:
    entries: list[dict[str, Any]] = []

    for section in sections:
        title = str(section.get("title") or "").strip()
        if not title or title == "요약" or title in _REPORT_DIAGNOSTIC_TITLES:
            continue
        paragraphs = _section_meaningful_paragraphs(section)
        items = _section_meaningful_items(section)
        raw_items = [
            _clean_panel_candidate(str(item or ""))
            for item in (section.get("items") or [])
            if _clean_panel_candidate(str(item or ""))
        ]
        company = ""
        broker = ""
        published_at = ""
        views = ""
        link = ""
        source = ""
        excerpt = ""
        bullets: list[str] = []

        content_lines = [*raw_items, *paragraphs]
        body_paragraphs: list[str] = []
        for line in content_lines:
            lowered = line.lower()
            if lowered.startswith("company:"):
                company = line.split(":", 1)[1].strip()
                continue
            if lowered.startswith("broker:"):
                broker = line.split(":", 1)[1].strip()
                continue
            if lowered.startswith("date:"):
                published_at = line.split(":", 1)[1].strip()
                continue
            if lowered.startswith("published:"):
                published_at = line.split(":", 1)[1].strip()
                continue
            if lowered.startswith("filing date:"):
                published_at = normalize_compact_date(line.split(":", 1)[1].strip())
                continue
            if lowered.startswith("receipt date:"):
                published_at = normalize_compact_date(line.split(":", 1)[1].strip())
                continue
            if lowered.startswith("views:"):
                views = line.split(":", 1)[1].strip()
                continue
            if lowered.startswith("pdf:"):
                link = line.split(":", 1)[1].strip()
                continue
            if lowered.startswith("link:") or lowered.startswith("url:"):
                link = line.split(":", 1)[1].strip()
                continue
            if lowered.startswith("source:"):
                source = line.split(":", 1)[1].strip()
                continue
            if lowered.startswith("original-text excerpt:"):
                excerpt = line.split(":", 1)[1].strip()
                continue
            if line in items:
                bullets.append(line)
            else:
                body_paragraphs.append(line)

        summary = body_paragraphs[0] if body_paragraphs else (excerpt or (bullets[0] if bullets else ""))
        summary_text = summary or excerpt
        source = source or infer_report_source(title, summary_text)
        company = company or infer_report_company(title, summary_text)
        broker = broker or infer_report_broker(title, summary_text)
        published_at = published_at or infer_report_published_at(title, summary_text)
        action_entries = _extract_broker_action_entries(
            [*body_paragraphs, *bullets],
            fallback_link=link,
        )
        if action_entries:
            broker = broker or action_entries[0].get("broker", "")
            published_at = published_at or action_entries[0].get("published_at", "")
        entries.append(
            {
                "title": title,
                "summary": summary,
                "bullets": bullets[:5],
                "company": company,
                "broker": broker,
                "published_at": published_at,
                "views": views,
                "link": link,
                "source": source,
                "excerpt": excerpt or summary,
                "category": title,
                "action_entries": action_entries,
            }
        )

    return entries


def infer_report_source(title: str, summary: str) -> str:
    haystack = " ".join(part for part in [title, summary] if part).lower()
    if "thinkpool" in haystack:
        return "ThinkPool 구조화 시그널"
    if _REPORT_DAY_PREFIX_RE.search(title):
        return "ThinkPool 구조화 시그널"
    if "opendart" in haystack or "periodic-report body" in haystack or "report body snapshot" in haystack:
        return "OpenDART 본문"
    if "official sec filing body" in haystack or "sec filing body" in haystack:
        return "SEC 공시 본문"
    if (
        "broker action" in haystack
        or "broker research" in haystack
        or "broker coverage" in haystack
        or "recommendation" in haystack
        or "rating" in haystack
    ):
        return "브로커 코멘터리 다이제스트"
    if "earnings call transcript" in haystack or "management commentary" in haystack:
        return "실적발표/공시 내러티브"
    if "naver" in haystack:
        return "Naver 증권사 리포트"
    return ""


def infer_report_company(title: str, summary: str) -> str:
    if match := _REPORT_QUOTED_COMPANY_RE.search(summary or title):
        return match.group(1).strip()
    if match := _REPORT_DAY_PREFIX_RE.search(title):
        return match.group(2).strip()
    if match := _REPORT_TITLE_FOR_TICKER_RE.search(title):
        return match.group(1).strip()
    return ""


def infer_report_broker(title: str, summary: str) -> str:
    if match := _REPORT_ACTION_BROKER_RE.search(summary):
        return match.group(1).strip()
    if match := _REPORT_FIRM_FIELD_RE.search(summary):
        return match.group(1).strip()
    if match := _REPORT_TRAILING_BROKER_RE.search(summary):
        return match.group(1).strip()
    return ""


def infer_report_published_at(title: str, summary: str) -> str:
    for candidate in (summary, title):
        if match := _REPORT_BRACKET_DATE_RE.search(candidate):
            return match.group(1)
        if match := _REPORT_DAY_PREFIX_RE.search(candidate):
            return match.group(1)
        if match := _REPORT_ISO_DATE_PREFIX_RE.search(candidate):
            return match.group(1)
        if match := _REPORT_DOTTED_DATE_RE.search(candidate):
            return match.group(1)
    return ""


def infer_filing_source(title: str) -> str:
    lowered = title.lower()
    if lowered.startswith("opendart"):
        if "note section" in lowered:
            return "OpenDART 주석"
        if "report body" in lowered or "periodic-report body" in lowered:
            return "OpenDART 본문"
        return "OpenDART 공시"
    if lowered.startswith("sec"):
        if "note section" in lowered:
            return "SEC 주석"
        if "filing body" in lowered or "filing" in lowered:
            return "SEC 공시 본문"
    return ""


def normalize_compact_date(value: str) -> str:
    normalized = str(value or "").strip()
    if match := _BASIC_YYYYMMDD_RE.fullmatch(normalized):
        return f"{match.group(1)}-{match.group(2)}-{match.group(3)}"
    return normalized


def _dedupe_preserving_order(values: list[str]) -> list[str]:
    seen: set[str] = set()
    unique: list[str] = []
    for value in values:
        normalized = str(value or "").strip()
        if not normalized or normalized in seen:
            continue
        seen.add(normalized)
        unique.append(normalized)
    return unique


def _filing_analysis_section_title(title: str) -> str:
    if title == "Body excerpts":
        return "본문 발췌"
    if title == "Prioritized note paragraphs":
        return "주석 하이라이트"
    if title == "Identified note headings":
        return "주석 항목"
    return title


def _build_filing_analysis_section(section: dict[str, Any]) -> dict[str, Any] | None:
    title = str(section.get("title") or "").strip()
    if title not in {"Body excerpts", "Prioritized note paragraphs", "Identified note headings"}:
        return None

    items = _dedupe_preserving_order(_section_meaningful_items(section))
    paragraphs = _dedupe_preserving_order(_section_meaningful_paragraphs(section))
    if not items and not paragraphs:
        return None
    return {
        "title": _filing_analysis_section_title(title),
        "items": items[:6],
        "paragraphs": paragraphs[:3],
    }


def _filing_entry_dedupe_key(entry: dict[str, Any]) -> str:
    for key in ("receipt_no", "accession_no", "link"):
        value = str(entry.get(key) or "").strip()
        if value:
            return value
    return "|".join(
        [
            str(entry.get("source") or "").strip(),
            str(entry.get("form") or "").strip(),
            str(entry.get("filed_at") or "").strip(),
            str(entry.get("title") or "").strip(),
        ]
    )


def _is_filing_metadata_summary(value: str) -> bool:
    normalized = str(value or "").strip().lower()
    if not normalized:
        return True
    return normalized.startswith(
        (
            "report:",
            "form:",
            "receipt date:",
            "receipt no:",
            "accession no:",
            "filing date:",
            "link:",
            "note sections identified:",
            "note paragraphs collected:",
        )
    )


def _merge_filing_entry(existing: dict[str, Any], incoming: dict[str, Any]) -> dict[str, Any]:
    for key in ("link", "source", "form", "filed_at", "accession_no", "receipt_date", "receipt_no"):
        if not str(existing.get(key) or "").strip():
            existing[key] = incoming.get(key, "")

    existing_summary = str(existing.get("summary") or "").strip()
    incoming_summary = str(incoming.get("summary") or "").strip()
    if (not existing_summary or _is_filing_metadata_summary(existing_summary)) and incoming_summary:
        existing["summary"] = incoming_summary
        existing["excerpt"] = incoming_summary

    existing["bullets"] = _dedupe_preserving_order(
        [*(existing.get("bullets") or []), *(incoming.get("bullets") or [])]
    )[:6]

    merged_sections: dict[str, dict[str, Any]] = {}
    for raw_section in [*(existing.get("analysis_sections") or []), *(incoming.get("analysis_sections") or [])]:
        if not isinstance(raw_section, dict):
            continue
        section_title = str(raw_section.get("title") or "").strip()
        if not section_title:
            continue
        section = merged_sections.setdefault(
            section_title,
            {"title": section_title, "items": [], "paragraphs": []},
        )
        section["items"] = _dedupe_preserving_order(
            [*section["items"], *(raw_section.get("items") or [])]
        )[:6]
        section["paragraphs"] = _dedupe_preserving_order(
            [*section["paragraphs"], *(raw_section.get("paragraphs") or [])]
        )[:3]
    existing["analysis_sections"] = list(merged_sections.values())

    incoming_source = str(incoming.get("source") or "").strip()
    existing_source = str(existing.get("source") or "").strip()
    if existing_source in {"OpenDART 본문", "OpenDART 주석"} and incoming_source.startswith("OpenDART"):
        existing["source"] = "OpenDART 공시"
    if existing_source in {"SEC 공시 본문", "SEC 주석"} and incoming_source.startswith("SEC"):
        existing["source"] = "SEC 공시"
    return existing


def extract_filing_entries(sections: list[dict[str, Any]]) -> list[dict[str, Any]]:
    entries: list[dict[str, Any]] = []
    entries_by_key: dict[str, dict[str, Any]] = {}
    current_entry: dict[str, Any] | None = None

    for section in sections:
        title = str(section.get("title") or "").strip()
        if not title or title == "요약":
            continue
        if title in _FILING_DIAGNOSTIC_TITLES:
            if current_entry is not None:
                analysis_section = _build_filing_analysis_section(section)
                if analysis_section is not None:
                    _merge_filing_entry(
                        current_entry,
                        {"analysis_sections": [analysis_section]},
                    )
            continue

        link = ""
        source = ""
        form = ""
        filed_at = ""
        accession_no = ""
        receipt_date = ""
        receipt_no = ""
        for raw_value in [*(section.get("paragraphs") or []), *(section.get("items") or [])]:
            normalized = str(raw_value or "").strip()
            if normalized.startswith("Link:"):
                link = normalized.removeprefix("Link:").strip()
                continue
            lowered = normalized.lower()
            if lowered.startswith("source:"):
                source = normalized.split(":", 1)[1].strip()
                continue
            if lowered.startswith("form:"):
                form = normalized.split(":", 1)[1].strip()
                continue
            if lowered.startswith("report:") and not form:
                form = normalized.split(":", 1)[1].strip()
                continue
            if lowered.startswith("filing date:"):
                filed_at = normalized.split(":", 1)[1].strip()
                continue
            if lowered.startswith("accession no:"):
                accession_no = normalized.split(":", 1)[1].strip()
                continue
            if lowered.startswith("receipt date:"):
                receipt_date = normalized.split(":", 1)[1].strip()
                continue
            if lowered.startswith("receipt no:"):
                receipt_no = normalized.split(":", 1)[1].strip()
                continue

        paragraphs = [
            _clean_panel_candidate(paragraph)
            for paragraph in (section.get("paragraphs") or [])
            if _clean_panel_candidate(paragraph)
            and not _clean_panel_candidate(paragraph).lower().startswith("link:")
        ]
        bullets = [
            item
            for item in _section_meaningful_items(section)
            if not item.lower().startswith(
                (
                    "link:",
                    "source:",
                    "form:",
                    "filing date:",
                    "accession no:",
                    "receipt date:",
                    "receipt no:",
                )
            )
        ][:5]
        summary = paragraphs[0] if paragraphs else (bullets[0] if bullets else "")
        if not source:
            source = infer_filing_source(title)
        if not filed_at and receipt_date:
            filed_at = normalize_compact_date(receipt_date)
        if not accession_no and receipt_no:
            accession_no = receipt_no
        entry = {
            "title": title,
            "link": link,
            "source": source,
            "form": form,
            "filed_at": filed_at,
            "accession_no": accession_no,
            "receipt_date": receipt_date,
            "receipt_no": receipt_no,
            "summary": summary,
            "excerpt": summary,
            "bullets": bullets,
            "analysis_sections": [],
        }
        dedupe_key = _filing_entry_dedupe_key(entry)
        existing = entries_by_key.get(dedupe_key)
        if existing is None:
            entries.append(entry)
            entries_by_key[dedupe_key] = entry
            current_entry = entry
            continue
        _merge_filing_entry(existing, entry)
        current_entry = existing

    return entries
