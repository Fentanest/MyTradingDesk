"""병합된 microstructure 블록을 섹션 단위로 다시 쪼개는 헬퍼.

애널리스트 번들은 데스크 카드와 다른 조합을 쓴다 — 10단계 호가창은 빼고
(분석 런이 수십 분이라 결정 시점에는 낡은 스냅샷), 파생과 미시구조를 나눠
같은 문자열이 프롬프트에 세 번 실리던 중복을 없앤다.
"""

from __future__ import annotations

from service.providers.adapters.kr_microstructure import (
    DERIVATIVES_HEADINGS,
    ORDER_BOOK_HEADING,
    select_microstructure_sections,
    split_microstructure_sections,
)

MERGED = """## Full 10-level order-book snapshot for 000660.KS

- L1: bid 1 x 2 | ask 3 x 4

## Options chain analysis for 000660.KS

- Status: not fetched

## Official KIS domestic futureoption board summary

- 미니F 202608: 1,070.34p

## Korean institutional / broker flow for 000660.KS

- 매도 상위: 골드만삭스

## Korean short-selling data for 000660.KS

- 공매도 비율 2.25%"""


def test_split_returns_one_entry_per_heading():
    sections = split_microstructure_sections(MERGED)

    assert list(sections) == [
        "## Full 10-level order-book snapshot for 000660.KS",
        "## Options chain analysis for 000660.KS",
        "## Official KIS domestic futureoption board summary",
        "## Korean institutional / broker flow for 000660.KS",
        "## Korean short-selling data for 000660.KS",
    ]
    assert "L1: bid 1 x 2" in sections["## Full 10-level order-book snapshot for 000660.KS"]


def test_excluding_the_order_book_keeps_everything_else():
    picked = select_microstructure_sections(MERGED, exclude=(ORDER_BOOK_HEADING,))

    assert "10-level order-book" not in picked
    assert "Options chain analysis" in picked
    assert "institutional / broker flow" in picked


def test_analyst_split_has_no_overlap_between_micro_and_derivatives():
    micro = select_microstructure_sections(
        MERGED, exclude=(ORDER_BOOK_HEADING,) + DERIVATIVES_HEADINGS
    )
    derivatives = select_microstructure_sections(MERGED, include=DERIVATIVES_HEADINGS)

    # 같은 문자열이 두 키에 동시에 실리면 프롬프트에 중복 인쇄된다.
    assert micro != derivatives
    assert "Options chain analysis" not in micro
    assert "institutional / broker flow" not in derivatives
    assert "10-level order-book" not in micro and "10-level order-book" not in derivatives


def test_unheaded_placeholder_survives_exclusion():
    """헤딩 없는 오류 플레이스홀더가 통째로 사라지면 안 된다."""
    block = "<orderbook unavailable: TimeoutError>"

    assert select_microstructure_sections(block, exclude=(ORDER_BOOK_HEADING,)) == block


def test_unheaded_fragment_is_dropped_in_include_mode():
    block = "<orderbook unavailable: TimeoutError>"

    assert select_microstructure_sections(block, include=DERIVATIVES_HEADINGS) == ""


def test_empty_input_is_empty_output():
    assert split_microstructure_sections("") == {}
    assert select_microstructure_sections("", exclude=(ORDER_BOOK_HEADING,)) == ""
