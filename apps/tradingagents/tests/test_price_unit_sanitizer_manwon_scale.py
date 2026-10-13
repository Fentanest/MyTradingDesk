"""The KRW sanitizer must cover 만원 notation, in both directions.

Every 10x accident seen in production was a 만원/원 mix-up, and the one that
reached the saved investment plan was 10x *too large* — the direction the old
sanitizer could not even express.
"""

from __future__ import annotations

import pytest

from tradingagents.agents.utils.agent_utils import sanitize_decision_price_units

from .price_unit_guardrail_test_support import (
    KR_REFERENCE_PRICE,
    KR_TICKER,
    RM_TEN_TIMES_TOO_HIGH,
    RM_TEN_TIMES_TOO_HIGH_FIXED,
)


def _sanitize(text: str) -> str:
    return sanitize_decision_price_units(text, KR_TICKER, "kr", KR_REFERENCE_PRICE)


@pytest.mark.unit
class TestSanitizerHandlesManwon:
    def test_real_research_manager_ten_times_too_high_is_corrected(self):
        assert _sanitize(RM_TEN_TIMES_TOO_HIGH) == RM_TEN_TIMES_TOO_HIGH_FIXED

    def test_manwon_ten_times_too_low_is_corrected(self):
        assert _sanitize("목표가 18.16만원") == "목표가 181.6만원"

    def test_manwon_with_a_space_before_won_is_covered(self):
        assert _sanitize("손절 2,100만 원 이탈 시") == "손절 210만 원 이탈 시"

    def test_won_notation_ten_times_too_high_is_corrected(self):
        assert _sanitize("**목표가**: 18,160,000원") == "**목표가**: 1,816,000원"

    def test_won_notation_ten_times_too_low_is_corrected(self):
        assert _sanitize("손절가 151,400원으로 설정") == "손절가 1,514,000원으로 설정"

    def test_correct_manwon_levels_keep_their_exact_spelling(self):
        text = "조건부 추가: 170~175만원 구간에서 +25%, 210만원 돌파 시 잔여 +25%"
        assert _sanitize(text) == text

    def test_market_cap_in_jo_is_left_to_the_prompt_guardrail(self):
        # 조/억은 비교할 기준량이 없어 코드가 고칠 수 없다. 손대지 않는 것이 계약이다.
        text = "시가총액 약 129.4조 원, 일평균 거래량 약 587만 주"
        assert _sanitize(text) == text


@pytest.mark.unit
class TestSanitizerStructuredLabels:
    def test_entry_price_ten_times_too_low_is_corrected(self):
        assert _sanitize("**Entry Price**: 181600.0") == "**Entry Price**: 1816000.0"

    def test_entry_price_ten_times_too_high_is_corrected(self):
        assert _sanitize("**Entry Price**: 21000000.0") == "**Entry Price**: 2100000.0"

    def test_correct_entry_price_is_byte_identical(self):
        assert _sanitize("**Entry Price**: 1816000.0") == "**Entry Price**: 1816000.0"

    def test_sanitizing_twice_is_idempotent(self):
        once = _sanitize(RM_TEN_TIMES_TOO_HIGH)
        assert _sanitize(once) == once


@pytest.mark.unit
class TestSanitizerGuards:
    def test_missing_reference_price_is_a_no_op(self):
        text = "목표가 18,160,000원"
        assert sanitize_decision_price_units(text, KR_TICKER, "kr", None) == text

    def test_cheap_names_stay_out_of_scope(self):
        # 저가주는 10배 창에 걸리는 숫자가 '다른 수량'일 확률이 훨씬 높다.
        text = "목표가 6,500원"
        assert sanitize_decision_price_units(text, KR_TICKER, "kr", 71_300.0) == text
