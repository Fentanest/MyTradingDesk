"""Pure filing note-section detection and extraction helpers.

OpenDART periodic reports are XML-derived Korean document blocks, while SEC
filings are English HTML-derived blocks. Both services historically carried
the same heading predicates, paragraph scoring, and section grouping logic.
This module holds the deterministic core so context-service and TradingAgents
can share it without any network, cache, or credential side effects.
"""

from __future__ import annotations

import re
from collections.abc import Callable, Mapping, Sequence

OPENDART_NOTE_KEYWORDS = (
    "주석",
    "회계정책",
    "금융상품",
    "재고자산",
    "유형자산",
    "무형자산",
    "리스",
    "우발",
    "충당",
    "차입",
    "현금흐름",
    "매출",
    "영업부문",
    "특수관계",
    "파생",
    "공정가치",
    "세금",
    "소송",
)

SEC_FILING_PRIORITY_KEYWORDS = (
    "revenue",
    "margin",
    "guidance",
    "demand",
    "inventory",
    "lease",
    "debt",
    "liquidity",
    "cash flow",
    "impairment",
    "restructuring",
    "contingenc",
    "litigation",
    "tax",
    "goodwill",
    "segment",
    "concentration",
    "related party",
    "share-based",
    "stock-based",
    "credit",
    "covenant",
    "capital expenditure",
    "backlog",
    "supply",
)

SEC_QUALITATIVE_TERMS = (
    "material",
    "significant",
    "increase",
    "decrease",
    "risk",
    "uncertain",
)

SEC_RICH_NOTE_TOPICS = (
    "ACCOUNTING POLIC",
    "REVENUE",
    "LEASE",
    "DEBT",
    "INVENTOR",
    "GOODWILL",
    "SEGMENT",
    "RELATED PARTY",
    "CONTINGENC",
    "LITIGATION",
    "FAIR VALUE",
    "INCOME TAX",
    "SHARE-BASED",
    "STOCK-BASED",
    "EARNINGS PER SHARE",
)

_SEC_HEADING_TAG_NAMES = frozenset({"h1", "h2", "h3", "h4", "h5", "h6"})


def looks_like_opendart_heading(text: str) -> bool:
    """Detect Korean note headings among OpenDART document blocks."""
    return len(text) <= 140 and any(
        [
            "주석" in text,
            bool(re.match(r"^주석\s*\d+", text)),
            bool(re.match(r"^\d+\.\s*", text)),
            "회계정책" in text,
            "재무제표" in text,
        ]
    )


def is_opendart_note_heading(
    text: str,
    *,
    keywords: Sequence[str] = OPENDART_NOTE_KEYWORDS,
) -> bool:
    """Return whether a Korean block introduces a note section."""
    return "주석" in text or any(keyword in text for keyword in keywords)


def score_opendart_paragraph(
    text: str,
    heading: str = "",
    *,
    keywords: Sequence[str] = OPENDART_NOTE_KEYWORDS,
) -> int:
    """Prioritize Korean note paragraphs by numeric density and key topics."""
    haystack = f"{heading} {text}"
    score = min(8, len(re.findall(r"\b\d[\d,.\-()%]*\b", text)))
    for keyword in keywords:
        if keyword in haystack:
            score += 3
    if len(text) >= 160:
        score += 2
    if any(term in haystack for term in ("증가", "감소", "중요", "변동", "손상", "위험", "불확실")):
        score += 2
    return score


def extract_opendart_note_sections(
    ordered_blocks: Sequence[tuple[str, str]],
    *,
    keywords: Sequence[str] = OPENDART_NOTE_KEYWORDS,
) -> dict[str, list[str]]:
    """Group OpenDART note paragraphs under their note headings."""
    sections: dict[str, list[str]] = {}
    current_heading: str | None = None
    notes_started = False
    for kind, text in ordered_blocks:
        if kind == "heading":
            if is_opendart_note_heading(text, keywords=keywords):
                notes_started = True
                current_heading = text
                sections.setdefault(current_heading, [])
                continue
            if notes_started and len(text) <= 160:
                current_heading = text
                sections.setdefault(current_heading, [])
                continue
        elif notes_started and current_heading:
            sections[current_heading].append(text)

    if not sections:
        fallback_paragraphs = [
            text
            for kind, text in ordered_blocks
            if kind == "paragraph"
            and score_opendart_paragraph(text, keywords=keywords) >= 10
        ]
        if fallback_paragraphs:
            sections["비정형 주석성 문단"] = fallback_paragraphs
    return sections


def looks_like_sec_heading(
    text: str,
    tag_name: str,
    *,
    include_disclosure_markers: bool = True,
    uppercase_heading_only: bool = False,
) -> bool:
    """Detect headings in SEC filing HTML blocks.

    Defaults preserve the context-service US adapter behavior. TradingAgents
    historically used ``include_disclosure_markers=False`` and enabled the
    all-uppercase heading signal.
    """
    upper = text.upper()
    if tag_name in _SEC_HEADING_TAG_NAMES:
        return True
    if len(text) > 180:
        return False
    matched = any(
        [
            bool(re.match(r"^(ITEM|PART)\s+[0-9A-Z]", upper)),
            bool(re.match(r"^NOTE\s+[0-9A-Z]", upper)),
            "NOTES TO CONSOLIDATED" in upper,
            "MANAGEMENT'S DISCUSSION" in upper,
        ]
    )
    if include_disclosure_markers:
        matched = matched or any(
            [
                "QUANTITATIVE AND QUALITATIVE DISCLOSURES" in upper,
                "RISK FACTORS" in upper,
            ]
        )
    if uppercase_heading_only and upper == text and len(text) <= 120:
        matched = True
    return matched


def is_sec_note_heading(
    text: str,
    *,
    include_topics: bool = False,
) -> bool:
    """Return whether an English SEC heading introduces note disclosures."""
    upper = text.upper()
    if "NOTES TO CONSOLIDATED" in upper or bool(re.match(r"^NOTE\s+[0-9A-Z]", upper)):
        return True
    if not include_topics:
        return False
    return (
        "NOTES TO UNAUDITED" in upper
        or "FOOTNOTE" in upper
        or any(topic in upper for topic in SEC_RICH_NOTE_TOPICS)
    )


def is_sec_stop_heading(
    text: str,
    *,
    include_item_and_md: bool = True,
    include_signatures_and_exhibits: bool = False,
) -> bool:
    """Return whether a heading ends the SEC note-section region."""
    upper = text.upper()
    if include_item_and_md and (
        bool(re.match(r"^(ITEM|PART)\s+[0-9A-Z]", upper))
        or "MANAGEMENT'S DISCUSSION" in upper
    ):
        return True
    return include_signatures_and_exhibits and (
        "SIGNATURES" in upper or "EXHIBIT" in upper
    )


def score_sec_paragraph(
    text: str,
    heading: str = "",
    *,
    keywords: Sequence[str] = SEC_FILING_PRIORITY_KEYWORDS,
    keyword_weight: int = 4,
    number_token_bonus: int = 0,
    long_threshold: int = 220,
    long_inclusive: bool = False,
    long_bonus: int = 1,
    digit_bonus: int = 1,
    qualitative_terms: Sequence[str] = SEC_QUALITATIVE_TERMS,
    qualitative_bonus: int = 0,
) -> int:
    """Prioritize English SEC filing paragraphs.

    Defaults preserve the context-service US adapter scoring; TradingAgents
    used ``keyword_weight=3``, ``number_token_bonus=1``,
    ``long_threshold=180, long_inclusive=True, long_bonus=2``,
    ``digit_bonus=0``, and ``qualitative_bonus=2``.
    """
    haystack = f"{heading} {text}".lower()
    score = 0
    if number_token_bonus:
        score += min(8, len(re.findall(r"\b\d[\d,.\-()%]*\b", text)))
    for keyword in keywords:
        if keyword in haystack:
            score += keyword_weight
    too_long = len(text) >= long_threshold if long_inclusive else len(text) > long_threshold
    if too_long:
        score += long_bonus
    if digit_bonus and any(ch.isdigit() for ch in text):
        score += digit_bonus
    if qualitative_bonus and any(term in haystack for term in qualitative_terms):
        score += qualitative_bonus
    return score


def extract_sec_note_sections(
    blocks: Sequence[Mapping[str, str]],
    *,
    is_note_heading: Callable[[str], bool] = is_sec_note_heading,
    is_stop_heading: Callable[[str], bool] = is_sec_stop_heading,
    score_paragraph: Callable[[str, str], int] = score_sec_paragraph,
) -> dict[str, list[str]]:
    """Group SEC filing paragraphs under their note headings."""
    sections: dict[str, list[str]] = {}
    notes_started = False
    current_heading: str | None = None

    for block in blocks:
        text = block["text"]
        if block["kind"] == "heading":
            if is_note_heading(text):
                notes_started = True
                current_heading = text
                sections.setdefault(current_heading, [])
                continue
            if notes_started:
                if is_stop_heading(text):
                    break
                if len(text) <= 180:
                    current_heading = text
                    sections.setdefault(current_heading, [])
                    continue
        elif notes_started and current_heading and len(text) >= 60:
            sections[current_heading].append(text)

    if sections:
        return sections

    fallback_paragraphs = [
        block["text"]
        for block in blocks
        if block["kind"] == "paragraph" and score_paragraph(block["text"], "") >= 10
    ]
    if fallback_paragraphs:
        return {"Unlabeled filing note-like disclosures": fallback_paragraphs}
    return {}


__all__ = [
    "OPENDART_NOTE_KEYWORDS",
    "SEC_FILING_PRIORITY_KEYWORDS",
    "SEC_QUALITATIVE_TERMS",
    "SEC_RICH_NOTE_TOPICS",
    "extract_opendart_note_sections",
    "extract_sec_note_sections",
    "is_opendart_note_heading",
    "is_sec_note_heading",
    "is_sec_stop_heading",
    "looks_like_opendart_heading",
    "looks_like_sec_heading",
    "score_opendart_paragraph",
    "score_sec_paragraph",
]
