"""KSIC 업종코드 -> KRX 업종 지수 매핑.

KRX 종목기본정보의 `SECT_TP_NM` 은 유가증권 종목에서 비어 있어 업종을 못 준다.
그래서 DART `induty_code`(KSIC)를 쓴다. 매핑이 안 되면 **틀린 업종을 붙이지 않고**
None 을 돌려주고, 호출부는 업종 리더보드로 대체한다.
"""

from __future__ import annotations

import pytest

from service.providers.adapters.kr_index import resolve_sector_index


@pytest.mark.parametrize(
    "code, expected_index, expected_semis",
    [
        ("2612", "KRX 반도체", True),   # SK하이닉스 실측값
        ("2611", "KRX 반도체", True),
        ("2620", "KRX 정보기술", True),
        ("3011", "KRX 자동차", False),
        ("6411", "KRX 은행", False),
        ("2110", "KRX 헬스케어", False),
    ],
)
def test_known_industries_map_to_their_sector(code, expected_index, expected_semis):
    index_name, is_semis = resolve_sector_index(code)

    assert index_name == expected_index
    assert is_semis is expected_semis


def test_longer_prefix_wins_over_shorter():
    """261(반도체)이 26(전자부품 전반)보다 먼저 잡혀야 한다."""
    assert resolve_sector_index("2612")[0] == "KRX 반도체"
    assert resolve_sector_index("2699")[0] == "KRX 정보기술"


@pytest.mark.parametrize("code", [None, "", "   ", "9999"])
def test_unmappable_industry_returns_none_instead_of_guessing(code):
    index_name, is_semis = resolve_sector_index(code)

    assert index_name is None
    assert is_semis is False


def test_sox_is_only_flagged_for_semiconductor_industries():
    assert resolve_sector_index("2612")[1] is True
    assert resolve_sector_index("6411")[1] is False
