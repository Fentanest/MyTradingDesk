"""The KRW sanitizer must never rescale a KRW amount that is not a price.

Regression for the observed corruption: on a 1,816,000원 name the sanitizer
scanned every ``NNN,NNN원`` in the text, so ATR (206,328원) and a per-share
dividend (210,000원) landed inside the 8x-12x window and were silently
multiplied by ten in the saved report.
"""

from __future__ import annotations

import pytest

from tradingagents.agents.utils.agent_utils import sanitize_decision_price_units

from .price_unit_guardrail_test_support import (
    CORRECT_PRICE_LINES,
    KR_REFERENCE_PRICE,
    KR_TICKER,
    NON_PRICE_KRW_LINES,
    US_TICKER,
)


@pytest.mark.unit
class TestSanitizerLeavesNonPriceAmountsAlone:
    @pytest.mark.parametrize("line", NON_PRICE_KRW_LINES)
    def test_non_price_krw_amounts_are_untouched(self, line):
        assert (
            sanitize_decision_price_units(line, KR_TICKER, "kr", KR_REFERENCE_PRICE)
            == line
        )

    @pytest.mark.parametrize("line", CORRECT_PRICE_LINES)
    def test_correct_price_levels_are_untouched(self, line):
        assert (
            sanitize_decision_price_units(line, KR_TICKER, "kr", KR_REFERENCE_PRICE)
            == line
        )

    def test_atr_and_dividend_in_one_block_stay_intact(self):
        block = "- 변동성: ATR 206,328원(일 11.4%)\n- 주당 배당금 210,000원 가정"
        assert (
            sanitize_decision_price_units(block, KR_TICKER, "kr", KR_REFERENCE_PRICE)
            == block
        )

    def test_context_window_does_not_leak_across_lines(self):
        # 윗줄의 '손절' 라벨이 아랫줄 ATR 숫자를 가격으로 오인해서는 안 된다.
        block = "**손절**: 1,514,000원\nATR 206,328원"
        assert (
            sanitize_decision_price_units(block, KR_TICKER, "kr", KR_REFERENCE_PRICE)
            == block
        )

    def test_non_kr_profile_is_a_no_op(self):
        text = "target 1,890,000원 / ATR 206,328원"
        assert sanitize_decision_price_units(text, US_TICKER, "us", 189.5) == text
