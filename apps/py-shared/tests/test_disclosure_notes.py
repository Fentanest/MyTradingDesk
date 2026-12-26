from __future__ import annotations

from functools import partial

from mtd_shared.disclosure_notes import (
    extract_opendart_note_sections,
    extract_sec_note_sections,
    is_opendart_note_heading,
    is_sec_note_heading,
    is_sec_stop_heading,
    looks_like_opendart_heading,
    looks_like_sec_heading,
    score_opendart_paragraph,
    score_sec_paragraph,
)


def test_opendart_heading_and_note_predicates() -> None:
    assert looks_like_opendart_heading("주석 1. 일반사항")
    assert looks_like_opendart_heading("2. 회계정책")
    assert looks_like_opendart_heading("재무제표 요약")
    assert not looks_like_opendart_heading("x" * 200 + "주석")
    assert not looks_like_opendart_heading("사업의 개요")
    assert is_opendart_note_heading("주석 3. 금융상품")
    assert is_opendart_note_heading("주요 회계정책")
    assert not is_opendart_note_heading("사업의 개요")


def test_opendart_paragraph_scoring() -> None:
    assert score_opendart_paragraph("plain") == 0
    long_text = "주석 " + " ".join(str(i) for i in range(1, 10)) + " " + "가" * 160
    # 8 numeric tokens + 2 keywords (주석/회계정책) * 3 + length bonus 2.
    assert score_opendart_paragraph(long_text, heading="회계정책") == 8 + 6 + 2
    assert score_opendart_paragraph("증가 위험", keywords=("증가",)) == 3 + 2
    assert score_opendart_paragraph("증가", keywords=()) == 2


def test_extract_opendart_note_sections_groups_and_fallback() -> None:
    blocks = [
        ("heading", "사업의 개요"),
        ("paragraph", "p0"),
        ("heading", "주석 1. 회계정책"),
        ("paragraph", "p1"),
        ("heading", "2. 일반사항"),
        ("paragraph", "p2"),
        ("heading", "주석 2. 금융상품"),
        ("paragraph", "p3"),
    ]
    sections = extract_opendart_note_sections(blocks)
    assert list(sections) == ["주석 1. 회계정책", "2. 일반사항", "주석 2. 금융상품"]
    assert sections["주석 1. 회계정책"] == ["p1"]
    assert sections["2. 일반사항"] == ["p2"]
    assert sections["주석 2. 금융상품"] == ["p3"]

    fallback_text = "주석 " + " ".join(str(i) for i in range(1, 10)) + " " + "가" * 160
    fallback = extract_opendart_note_sections([("paragraph", fallback_text)])
    assert fallback == {"비정형 주석성 문단": [fallback_text]}
    assert extract_opendart_note_sections([("paragraph", "plain")]) == {}


def test_sec_heading_predicates_match_both_service_variants() -> None:
    assert looks_like_sec_heading("Item 1A.", "p")
    assert looks_like_sec_heading("anything", "h2")
    assert looks_like_sec_heading("anything at all", "h1")
    assert looks_like_sec_heading("Risk Factors", "p")
    assert not looks_like_sec_heading(
        "Risk Factors",
        "p",
        include_disclosure_markers=False,
        uppercase_heading_only=True,
    )
    assert looks_like_sec_heading(
        "RISK FACTORS",
        "p",
        include_disclosure_markers=False,
        uppercase_heading_only=True,
    )
    assert looks_like_sec_heading("Part II", "p")
    assert not looks_like_sec_heading("x" * 181, "p")


def test_sec_note_and_stop_predicates_match_both_service_variants() -> None:
    assert is_sec_note_heading("Note 1. Revenue")
    assert is_sec_note_heading("Notes to Consolidated Financial Statements")
    assert not is_sec_note_heading("Revenue Recognition")
    assert not is_sec_note_heading("Notes to Unaudited Financial Statements")
    assert not is_sec_note_heading("Footnotes")
    assert is_sec_note_heading("Revenue Recognition", include_topics=True)
    assert is_sec_note_heading("Notes to Unaudited Financial Statements", include_topics=True)
    assert is_sec_note_heading("Footnote disclosures", include_topics=True)

    assert is_sec_stop_heading("Item 2. Properties")
    assert is_sec_stop_heading("Management's Discussion and Analysis")
    assert not is_sec_stop_heading("Signatures")
    assert is_sec_stop_heading(
        "Signatures",
        include_item_and_md=False,
        include_signatures_and_exhibits=True,
    )
    assert is_sec_stop_heading(
        "Exhibit 31.1",
        include_item_and_md=False,
        include_signatures_and_exhibits=True,
    )
    assert not is_sec_stop_heading(
        "Item 2. Properties",
        include_item_and_md=False,
        include_signatures_and_exhibits=True,
    )


def test_sec_paragraph_scoring_variants() -> None:
    assert score_sec_paragraph("Revenue 123") == 4 + 1
    assert score_sec_paragraph("Revenue 123", keyword_weight=3) == 3 + 1
    source_like = partial(
        score_sec_paragraph,
        keyword_weight=3,
        number_token_bonus=1,
        long_threshold=180,
        long_inclusive=True,
        long_bonus=2,
        digit_bonus=0,
        qualitative_bonus=2,
    )
    assert source_like("Revenue 123") == 1 + 3
    long_risk = "Revenue 123 " + "x" * 190 + " material"
    assert source_like(long_risk) == 1 + 3 + 2 + 2


def test_extract_sec_note_sections_default_and_source_variant() -> None:
    blocks = [
        {"kind": "paragraph", "text": "ignored before notes"},
        {"kind": "heading", "text": "Notes to Consolidated Financial Statements"},
        {"kind": "paragraph", "text": "A" * 60},
        {"kind": "paragraph", "text": "too short"},
        {"kind": "heading", "text": "Note 1. Revenue"},
        {"kind": "paragraph", "text": "B" * 60},
        {"kind": "heading", "text": "Item 2. Properties"},
        {"kind": "paragraph", "text": "C" * 60},
    ]
    sections = extract_sec_note_sections(blocks)
    assert sections == {
        "Notes to Consolidated Financial Statements": ["A" * 60],
        "Note 1. Revenue": ["B" * 60],
    }

    source_sections = extract_sec_note_sections(
        blocks,
        is_note_heading=partial(is_sec_note_heading, include_topics=True),
        is_stop_heading=partial(
            is_sec_stop_heading,
            include_item_and_md=False,
            include_signatures_and_exhibits=True,
        ),
        score_paragraph=score_sec_paragraph,
    )
    # Item 2 is not a stop heading for the source variant, so C remains in a new section.
    assert source_sections["Item 2. Properties"] == ["C" * 60]

    fallback_text = "revenue margin guidance demand inventory lease " + "x" * 200
    fallback = extract_sec_note_sections(
        [{"kind": "paragraph", "text": fallback_text}]
    )
    assert fallback == {"Unlabeled filing note-like disclosures": [fallback_text]}
    assert extract_sec_note_sections([{"kind": "paragraph", "text": "plain"}]) == {}


def test_extract_sec_note_sections_fallback_supports_strict_two_arg_scorer() -> None:
    calls: list[tuple[str, str]] = []

    def strict_scorer(text: str, heading: str) -> int:
        calls.append((text, heading))
        return 12 if "disclosure" in text else 0

    blocks = [
        {"kind": "paragraph", "text": "important disclosure paragraph"},
        {"kind": "paragraph", "text": "plain text"},
    ]
    sections = extract_sec_note_sections(blocks, score_paragraph=strict_scorer)
    assert sections == {
        "Unlabeled filing note-like disclosures": ["important disclosure paragraph"]
    }
    assert calls == [
        ("important disclosure paragraph", ""),
        ("plain text", ""),
    ]
