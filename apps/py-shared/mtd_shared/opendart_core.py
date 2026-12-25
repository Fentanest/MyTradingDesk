"""Pure OpenDART parsing, XML/ZIP extraction, and Markdown formatting.

Shared by context-service and TradingAgents OpenDART adapters. This module is
deterministic and side-effect free: HTTP transport, credential observation,
credential storage, threading/caching, and filesystem access stay in the
service adapters.
"""

from __future__ import annotations

import io
import re
import zipfile
from collections.abc import Callable, Iterable, Mapping, Sequence
from datetime import datetime
from typing import Any
from xml.etree import ElementTree

from .disclosure_notes import looks_like_opendart_heading, score_opendart_paragraph

OPENDART_PERIODIC_REPORT_NAMES = ("분기보고서", "반기보고서", "사업보고서")
OPENDART_REPORT_CODE_BY_PREFIX = {
    "분기보고서": "11013",
    "반기보고서": "11012",
    "사업보고서": "11011",
}
OPENDART_REPORT_PERIOD_RE = re.compile(r"\((\d{4})\.(\d{2})\)")
# list.json 의 report_nm 은 '공시구분+보고서명+기타정보'라 정정·첨부 머리말이 앞에 붙는다
# (공식 명세: '[기재정정] : 본 보고서명으로 이미 제출된 보고서의 기재내용이 변경되어 제출된 것임').
OPENDART_REPORT_HEAD_RE = re.compile(r"^(?:\[[^\]]*\]\s*)+")
OPENDART_NO_DATA_STATUS_CODES = {"013"}
OPENDART_HEADING_TAGS = ("TITLE", "SUBTITLE", "COVER-TITLE", "DOCUMENT-NAME")
OPENDART_PARAGRAPH_TAGS = ("P", "TD", "TU")
_DEFAULT_HEADING_TAG_ORDER = ("DOCUMENT-NAME", "COVER-TITLE", "TITLE", "SUBTITLE")
_DEFAULT_PARAGRAPH_TAG_PATTERN = r"<(?:P|TD|TU)[^>]*>(.*?)</(?:P|TD|TU)>"


def parse_corp_codes_zip(content: bytes) -> dict[str, dict]:
    """Parse OpenDART corpCode.xml ZIP payload into a stock-code mapping."""
    with zipfile.ZipFile(io.BytesIO(content)) as zf:
        xml_name = next(name for name in zf.namelist() if name.lower().endswith(".xml"))
        xml_bytes = zf.read(xml_name)

    root = ElementTree.fromstring(xml_bytes)
    mapping: dict[str, dict] = {}
    for entry in root.findall("list"):
        stock_code = (entry.findtext("stock_code") or "").strip()
        if not stock_code:
            continue
        mapping[stock_code] = {
            "corp_code": (entry.findtext("corp_code") or "").strip(),
            "corp_name": (entry.findtext("corp_name") or "").strip(),
            "stock_code": stock_code,
            "modify_date": (entry.findtext("modify_date") or "").strip(),
        }
    return mapping


def extract_document_xml_from_zip(content: bytes) -> str:
    """Decode the first XML entry from an OpenDART document ZIP payload."""
    with zipfile.ZipFile(io.BytesIO(content)) as zf:
        xml_name = next(name for name in zf.namelist() if name.lower().endswith(".xml"))
        return zf.read(xml_name).decode("utf-8", errors="ignore")


def clean_xml_fragment(fragment: str) -> str:
    """Strip tags and collapse whitespace from a raw XML fragment."""
    text = re.sub(r"<[^>]+>", " ", fragment)
    text = " ".join(text.split())
    return text.strip()


def extract_xml_regex_blocks(
    xml_text: str,
    *,
    max_heading_length: int = 160,
    min_paragraph_length: int = 30,
    max_paragraph_length: int = 1200,
    dedupe: bool = True,
) -> tuple[tuple[str, str], ...]:
    """Fallback regex block extraction for malformed OpenDART XML."""
    blocks: list[tuple[str, str]] = []
    seen: set[tuple[str, str]] = set()

    def _append_block(kind: str, text: str) -> None:
        key = (kind, text)
        if not text or (dedupe and key in seen):
            return
        if dedupe:
            seen.add(key)
        blocks.append(key)

    for tag_name in _DEFAULT_HEADING_TAG_ORDER:
        for match in re.findall(rf"<{tag_name}[^>]*>(.*?)</{tag_name}>", xml_text, flags=re.S):
            text = clean_xml_fragment(match)
            if text and len(text) <= max_heading_length:
                _append_block("heading", text)
    for match in re.findall(_DEFAULT_PARAGRAPH_TAG_PATTERN, xml_text, flags=re.S):
        text = clean_xml_fragment(match)
        if text and min_paragraph_length <= len(text) <= max_paragraph_length:
            _append_block("paragraph", text)
    return tuple(blocks)


def extract_xml_document_blocks(
    xml_text: str,
    *,
    heading_tags: Sequence[str] = OPENDART_HEADING_TAGS,
    paragraph_tags: Sequence[str] = OPENDART_PARAGRAPH_TAGS,
    max_heading_length: int = 160,
    min_paragraph_length: int = 30,
    max_paragraph_length: int = 1200,
    heading_predicate: Callable[[str], bool] | None = None,
    dedupe: bool = True,
) -> tuple[tuple[str, str], ...]:
    """Extract ordered heading/paragraph blocks from OpenDART document XML.

    ``heading_predicate`` mirrors the historical note-section path where a
    short element anywhere in the XML can be promoted to a heading.
    """
    blocks: list[tuple[str, str]] = []
    seen: set[tuple[str, str]] = set()

    def _append_block(kind: str, text: str) -> None:
        key = (kind, text)
        if not text or (dedupe and key in seen):
            return
        if dedupe:
            seen.add(key)
        blocks.append(key)

    try:
        root = ElementTree.fromstring(xml_text.encode("utf-8"))
        heading_tag_set = {tag.upper() for tag in heading_tags}
        paragraph_tag_set = {tag.upper() for tag in paragraph_tags}
        for elem in root.iter():
            tag = str(elem.tag).split("}")[-1].upper()
            text = " ".join(part.strip() for part in elem.itertext() if part and part.strip())
            text = " ".join(text.split())
            if not text:
                continue
            is_heading = tag in heading_tag_set or (
                heading_predicate is not None and heading_predicate(text)
            )
            if is_heading:
                if len(text) <= max_heading_length:
                    _append_block("heading", text)
            elif (
                tag in paragraph_tag_set
                and min_paragraph_length <= len(text) <= max_paragraph_length
            ):
                _append_block("paragraph", text)
    except Exception:
        blocks.extend(
            extract_xml_regex_blocks(
                xml_text,
                max_heading_length=max_heading_length,
                min_paragraph_length=min_paragraph_length,
                max_paragraph_length=max_paragraph_length,
                dedupe=dedupe,
            )
        )

    return tuple(blocks)


def classify_opendart_note_blocks(
    blocks: Iterable[tuple[str, str]],
    *,
    max_heading_length: int = 160,
    min_paragraph_length: int = 40,
    max_paragraph_length: int = 1200,
) -> tuple[tuple[str, str], ...]:
    """Reclassify extracted blocks for the Korean note-section analysis path."""
    ordered_blocks: list[tuple[str, str]] = []
    for kind, text in blocks:
        if kind == "heading" or looks_like_opendart_heading(text):
            if len(text) <= max_heading_length:
                ordered_blocks.append(("heading", text))
        elif kind == "paragraph" and min_paragraph_length <= len(text) <= max_paragraph_length:
            ordered_blocks.append(("paragraph", text))
    return tuple(ordered_blocks)


def collect_report_body_blocks(
    blocks: Iterable[tuple[str, str]],
    *,
    max_heading_length: int = 120,
    max_paragraph_length: int = 500,
) -> tuple[list[str], list[str]]:
    """Collect deduplicated headings and paragraphs for report body excerpts."""
    headings: list[str] = []
    paragraphs: list[str] = []
    for kind, text in blocks:
        if kind == "heading" and len(text) <= max_heading_length and text not in headings:
            headings.append(text)
        elif kind == "paragraph" and len(text) <= max_paragraph_length and text not in paragraphs:
            paragraphs.append(text)
    return headings, paragraphs


def select_relevant_paragraphs(
    paragraphs: Sequence[str],
    relevance_keywords: Sequence[str],
    max_paragraphs: int,
) -> list[str]:
    """Prefer paragraphs containing domain keywords, falling back to all."""
    relevant_paragraphs = [
        paragraph
        for paragraph in paragraphs
        if any(keyword in paragraph for keyword in relevance_keywords)
    ]
    return (relevant_paragraphs or list(paragraphs))[:max_paragraphs]


def periodic_lookup_window(
    curr_date: str | None = None,
    *,
    now: datetime | None = None,
    clamp_leap_day: bool = False,
) -> tuple[str, str]:
    """Return the one-year lookback window used for periodic report lookups."""
    end = datetime.strptime(curr_date, "%Y-%m-%d") if curr_date else (now or datetime.now())
    if clamp_leap_day and end.month == 2 and end.day == 29:
        start = end.replace(year=end.year - 1, day=28)
    else:
        start = end.replace(year=end.year - 1)
    return start.strftime("%Y-%m-%d"), end.strftime("%Y-%m-%d")


def base_report_name(report_name: str) -> str:
    """'[기재정정]사업보고서 (2023.12)' → '사업보고서 (2023.12)'."""
    return OPENDART_REPORT_HEAD_RE.sub("", report_name or "")


def periodic_report_sort_key(item: Mapping[str, Any]) -> tuple[str, str, str]:
    period = OPENDART_REPORT_PERIOD_RE.search(item.get("report_nm") or "")
    return (
        "".join(period.groups()) if period else "",
        item.get("rcept_dt") or "",
        item.get("rcept_no") or "",
    )


def periodic_report_key(item: Mapping[str, Any]) -> tuple[str, str]:
    name = base_report_name(item.get("report_nm") or "")
    kind = next(prefix for prefix in OPENDART_PERIODIC_REPORT_NAMES if name.startswith(prefix))
    return kind, periodic_report_sort_key(item)[0]


def report_code_from_name(report_name: str, fiscal_end_month: int | None = None) -> str | None:
    report_name = base_report_name(report_name)
    for prefix, code in OPENDART_REPORT_CODE_BY_PREFIX.items():
        if report_name.startswith(prefix):
            # 분기보고서는 회계연도 시작부터 3/9개월째다. 결산월 부재는 기존 선택 유지.
            if code == "11013":
                period = OPENDART_REPORT_PERIOD_RE.search(report_name)
                if period and fiscal_end_month is not None:
                    elapsed = (int(period.group(2)) - fiscal_end_month) % 12
                    if elapsed in (3, 9):
                        return "11013" if elapsed == 3 else "11014"
                if period and period.group(2) == "09":
                    return "11014"
            return code
    return None


def report_business_year(
    report: Mapping[str, Any],
    fiscal_end_month: int | None = None,
    *,
    preserve_period_text: bool = False,
) -> str:
    """결산월이 있으면 회계연도 시작 연도. 부재/보고기간 부재는 종전 선택을 보존한다."""
    period = OPENDART_REPORT_PERIOD_RE.search(report.get("report_nm") or "")
    if period:
        year, month = map(int, period.groups())
        if fiscal_end_month is not None:
            # 사업보고서 자체의 실제 결산월을 회사개요보다 우선한다.
            end_month = (
                month
                if base_report_name(report.get("report_nm") or "").startswith("사업보고서")
                else fiscal_end_month
            )
            year -= int(end_month != 12 and month <= end_month)
        if preserve_period_text:
            return period.group(1)
        return str(year)
    return (report.get("rcept_dt") or "")[:4]


def latest_statement_correction(reports: Sequence[Mapping[str, Any]]) -> str | None:
    """Return the latest structured-statement correction receipt, if any."""
    # Attachment-only amendments do not supersede the structured financial values.
    corrections = [
        item
        for item in reports
        if "[기재정정]" in str(item["report_nm"]).split(periodic_report_key(item)[0], 1)[0]
    ]
    latest = max(corrections, key=periodic_report_sort_key, default=None)
    return latest["rcept_no"] if latest else None


def statement_rows(payload: Mapping[str, Any], *, error_cls: type[Exception] = ValueError) -> list[dict]:
    if payload.get("status") == "013":
        return []
    rows = payload.get("list")
    if not isinstance(rows, list) or not rows:
        raise error_cls("OpenDART financial statement rows are missing or invalid")
    return rows


def statement_receipt(rows: Sequence[Mapping[str, Any]]) -> str | None:
    if not isinstance(rows, list) or any(not isinstance(row, dict) for row in rows):
        return None
    receipts = {str(row.get("rcept_no") or "").strip() for row in rows}
    return next(iter(receipts)) if len(receipts) == 1 and "" not in receipts else None


def latest_rows_until(
    rows: Sequence[dict],
    curr_date: str | None,
    limit: int,
) -> list[dict]:
    """접수일(rcept_dt, 'YYYY-MM-DD' 또는 'YYYYMMDD')이 분석일 이하인 건을 최신순으로 limit 건."""
    cutoff = (curr_date or "").replace("-", "")

    def _day(row: dict) -> str:
        return str(row.get("rcept_dt") or "").replace("-", "")

    kept = [row for row in rows if not cutoff or (_day(row) and _day(row) <= cutoff)]
    kept.sort(key=_day, reverse=True)
    return kept[:limit]


def format_company_overview(
    ticker: str,
    payload: Mapping[str, Any],
    *,
    retrieved_at: str | None = None,
) -> str:
    timestamp = retrieved_at or datetime.now().strftime("%Y-%m-%d %H:%M:%S")
    fields = [
        ("Corporation Name", payload.get("corp_name")),
        ("English Name", payload.get("corp_name_eng")),
        ("Stock Name", payload.get("stock_name")),
        ("Stock Code", payload.get("stock_code")),
        ("CEO", payload.get("ceo_nm")),
        ("Corporation Class", payload.get("corp_cls")),
        ("Industry Code", payload.get("induty_code")),
        ("Address", payload.get("adres")),
        ("Homepage", payload.get("hm_url")),
        ("IR URL", payload.get("ir_url")),
        ("Phone", payload.get("phn_no")),
        ("Fax", payload.get("fax_no")),
        ("Incorporation Date", payload.get("est_dt")),
        ("Fiscal Year End", payload.get("acc_mt")),
    ]
    lines = [f"# Official OpenDART Company Overview for {ticker}"]
    lines.append(f"# Data retrieved on: {timestamp}")
    lines.append("")
    for label, value in fields:
        if value:
            lines.append(f"{label}: {value}")
    return "\n".join(lines)


def format_recent_disclosures(
    ticker: str,
    start_date: str,
    end_date: str,
    items: Sequence[Mapping[str, Any]],
    *,
    limit: int = 20,
) -> str:
    lines = [f"## OpenDART disclosures for {ticker}, from {start_date} to {end_date}:", ""]
    for item in items[:limit]:
        corp_name = item.get("corp_name") or ticker
        report_nm = item.get("report_nm") or "No title"
        rcept_dt = item.get("rcept_dt") or "?"
        flr_nm = item.get("flr_nm") or "?"
        rcept_no = item.get("rcept_no") or ""
        rm = item.get("rm") or ""
        lines.append(f"### {report_nm} (company: {corp_name}, date: {rcept_dt}, filer: {flr_nm})")
        if rm:
            lines.append(f"Note: {rm}")
        if rcept_no:
            lines.append(f"Link: https://dart.fss.or.kr/dsaf001/main.do?rcpNo={rcept_no}")
        lines.append("")
    return "\n".join(lines).strip()


def format_financial_statement_details(
    ticker: str,
    report: Mapping[str, Any],
    rows: Sequence[Mapping[str, Any]],
    *,
    max_accounts: int = 50,
    values_receipt_no: str | None = None,
    corrected: bool = False,
) -> str:
    report_name = report.get("report_nm") or "Periodic report"
    key_account_names = {
        "자산총계",
        "유동자산",
        "비유동자산",
        "부채총계",
        "유동부채",
        "비유동부채",
        "자본총계",
        "매출액",
        "영업이익",
        "당기순이익",
        "영업활동현금흐름",
        "투자활동현금흐름",
        "재무활동현금흐름",
    }
    grouped: dict[str, list[Mapping[str, Any]]] = {}
    for row in rows:
        grouped.setdefault(row.get("sj_nm") or "기타", []).append(row)

    selected_no = report.get("rcept_no")
    values_no_line = (
        f"- Values receipt no: {values_receipt_no}"
        if values_receipt_no is not None and values_receipt_no != selected_no
        else ""
    )
    lines = [
        f"## OpenDART detailed financial statements for {ticker}",
        f"- Report: {report_name}",
        f"- Receipt date: {report.get('rcept_dt') or '?'}",
        f"- Receipt no: {report.get('rcept_no') or '?'}",
        *([values_no_line] if values_no_line else []),
        *(["- 정정 공시 반영"] if corrected else []),
        "",
        "### Key financial lines",
    ]
    for row in rows:
        if row.get("account_nm") in key_account_names:
            lines.append(
                f"- {row.get('sj_nm')}: {row.get('account_nm')} = "
                f"{row.get('thstrm_amount')} KRW "
                f"(prev: {row.get('frmtrm_amount')}, detail: {row.get('account_detail') or '-'})"
            )

    lines.append("")
    lines.append("### Detailed line items")
    rendered = 0
    for section_name, section_rows in grouped.items():
        lines.append(f"#### {section_name}")
        for row in section_rows:
            account_name = row.get("account_nm") or "Unknown account"
            account_detail = row.get("account_detail") or "-"
            lines.append(
                f"- {account_name}: {row.get('thstrm_amount')} KRW "
                f"(prev: {row.get('frmtrm_amount')}, detail: {account_detail})"
            )
            rendered += 1
            if rendered >= max_accounts:
                break
        lines.append("")
        if rendered >= max_accounts:
            break
    return "\n".join(lines).strip()


def format_periodic_report_body(
    ticker: str,
    report: Mapping[str, Any],
    headings: Sequence[str],
    selected_paragraphs: Sequence[str],
    *,
    max_headings: int = 10,
    include_link: bool = True,
) -> str:
    lines = [
        f"## OpenDART periodic-report body snapshot for {ticker}",
        f"- Report: {report.get('report_nm') or '?'}",
        f"- Receipt date: {report.get('rcept_dt') or '?'}",
        f"- Receipt no: {report.get('rcept_no') or '?'}",
    ]
    if include_link:
        lines.append(
            f"- Link: https://dart.fss.or.kr/dsaf001/main.do?rcpNo={report.get('rcept_no') or ''}"
        )
    lines.extend(["", "### Headings discovered"])
    for heading in headings[:max_headings]:
        lines.append(f"- {heading}")
    lines.append("")
    lines.append("### Body excerpts")
    for paragraph in selected_paragraphs:
        lines.append(f"- {paragraph}")
    return "\n".join(lines).strip()


def format_normalized_insider_activity(
    ticker: str,
    executive_rows: Sequence[Mapping[str, Any]],
    major_rows: Sequence[Mapping[str, Any]],
    *,
    max_items: int | None = None,
    delta_default: str = "0",
    failed_lines: Sequence[str] = (),
    blank_before_failed: bool = True,
) -> str:
    lines = [f"## Normalized Korean insider/shareholding activity for {ticker}"]
    if blank_before_failed:
        lines.append("")
        if failed_lines:
            lines.extend(failed_lines)
            lines.append("")
    else:
        lines.extend(failed_lines)
        lines.append("")

    selected_executive_rows = (
        executive_rows if max_items is None else executive_rows[:max_items]
    )
    selected_major_rows = major_rows if max_items is None else major_rows[:max_items]

    if selected_executive_rows:
        lines.append("### Executive / insider disclosures")
        for row in selected_executive_rows:
            delta = row.get("sp_stock_lmp_irds_cnt") or delta_default
            lines.append(
                f"- {row.get('rcept_dt')}: {row.get('repror')} "
                f"({row.get('isu_exctv_ofcps')}, {row.get('isu_exctv_rgist_at')}) "
                f"holding {row.get('sp_stock_lmp_cnt')} shares, delta {delta}, "
                f"stake {row.get('sp_stock_lmp_rate')}%"
            )
        lines.append("")

    if selected_major_rows:
        lines.append("### Major shareholder / 5%+ holder disclosures")
        for row in selected_major_rows:
            lines.append(
                f"- {row.get('rcept_dt')}: {row.get('repror')} "
                f"holding {row.get('stkqy')} shares ({row.get('stkrt')}%), "
                f"delta {row.get('stkqy_irds')} shares ({row.get('stkrt_irds')}%p). "
                f"Reason: {row.get('report_resn') or '-'}"
            )
        lines.append("")

    return "\n".join(lines).strip()


def prioritized_note_scored_rows(
    sections: Mapping[str, Sequence[str]],
    *,
    score_paragraph: Callable[[str, str], int] = score_opendart_paragraph,
) -> list[tuple[int, str, str]]:
    scored_rows: list[tuple[int, str, str]] = []
    for heading, paragraphs in sections.items():
        for paragraph in paragraphs:
            scored_rows.append((score_paragraph(paragraph, heading), heading, paragraph))
    scored_rows.sort(key=lambda item: (item[0], len(item[2])), reverse=True)
    return scored_rows


def format_prioritized_note_sections(
    ticker: str,
    report: Mapping[str, Any],
    sections: Mapping[str, Sequence[str]],
    *,
    max_sections: int = 12,
    max_paragraphs: int = 18,
    include_link: bool = True,
    scored_rows: Sequence[tuple[int, str, str]] | None = None,
    score_paragraph: Callable[[str, str], int] = score_opendart_paragraph,
) -> str:
    if scored_rows is None:
        scored_rows = prioritized_note_scored_rows(
            sections,
            score_paragraph=score_paragraph,
        )
    lines = [
        f"## OpenDART prioritized note-section analysis for {ticker}",
        f"- Report: {report.get('report_nm') or '?'}",
        f"- Receipt date: {report.get('rcept_dt') or '?'}",
        f"- Receipt no: {report.get('rcept_no') or '?'}",
    ]
    if include_link:
        lines.append(
            f"- Link: https://dart.fss.or.kr/dsaf001/main.do?rcpNo={report.get('rcept_no') or ''}"
        )
    lines.extend(
        [
            f"- Note sections identified: {len(sections)}",
            f"- Note paragraphs collected: {sum(len(value) for value in sections.values())}",
            "",
            "### Identified note headings",
        ]
    )
    for heading in list(sections.keys())[:max_sections]:
        lines.append(f"- {heading}")

    lines.append("")
    lines.append("### Prioritized note paragraphs")
    for score, heading, paragraph in scored_rows[:max_paragraphs]:
        lines.append(f"- [score={score}] {heading}: {paragraph}")

    lines.append("")
    lines.append("### Section coverage map")
    for heading in list(sections.keys())[:max_sections]:
        lines.append(f"#### {heading}")
        for paragraph in sections[heading][:2]:
            lines.append(f"- {paragraph}")
        lines.append("")
    return "\n".join(lines).strip()


__all__ = [
    "OPENDART_HEADING_TAGS",
    "OPENDART_NO_DATA_STATUS_CODES",
    "OPENDART_PARAGRAPH_TAGS",
    "OPENDART_PERIODIC_REPORT_NAMES",
    "OPENDART_REPORT_CODE_BY_PREFIX",
    "OPENDART_REPORT_HEAD_RE",
    "OPENDART_REPORT_PERIOD_RE",
    "base_report_name",
    "classify_opendart_note_blocks",
    "clean_xml_fragment",
    "collect_report_body_blocks",
    "extract_document_xml_from_zip",
    "extract_xml_document_blocks",
    "extract_xml_regex_blocks",
    "format_company_overview",
    "format_financial_statement_details",
    "format_normalized_insider_activity",
    "format_periodic_report_body",
    "format_prioritized_note_sections",
    "format_recent_disclosures",
    "latest_rows_until",
    "latest_statement_correction",
    "parse_corp_codes_zip",
    "periodic_lookup_window",
    "periodic_report_key",
    "periodic_report_sort_key",
    "prioritized_note_scored_rows",
    "report_business_year",
    "report_code_from_name",
    "select_relevant_paragraphs",
    "statement_receipt",
    "statement_rows",
]
