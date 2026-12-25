"""The prompt guardrail must warn about both 10x directions and never go silent.

Two failures are pinned here: the guardrail used to warn only about *dropping*
a zero while the observed accident added one, and it used to return an empty
string when no reference price could be extracted, removing every unit rule
from the Research Manager / Trader / Portfolio Manager prompts with nothing in
the prompt saying so.
"""

from __future__ import annotations

import pytest

from tradingagents.agents.utils.agent_utils import build_price_unit_guardrail

from .price_unit_guardrail_test_support import (
    KQ_TICKER,
    KR_REFERENCE_PRICE,
    KR_TICKER,
    US_GUARDRAIL_AT_189_50,
    US_TICKER,
)


@pytest.fixture()
def kr_guardrail() -> str:
    return build_price_unit_guardrail(KR_TICKER, "kr", KR_REFERENCE_PRICE)


@pytest.mark.unit
class TestKoreanGuardrailCoversBothDirections:
    def test_reference_price_is_stated_in_both_units(self, kr_guardrail):
        assert "1,816,000 KRW" in kr_guardrail
        assert "181.6만원" in kr_guardrail

    def test_adding_a_zero_is_called_out_as_loudly_as_dropping_one(self, kr_guardrail):
        assert "neither drop nor add a zero" in kr_guardrail
        assert "ten times too high" in kr_guardrail
        assert "ten times too low" in kr_guardrail

    def test_the_manwon_conversion_is_spelled_out_with_the_real_failure(self, kr_guardrail):
        # 실제 사고: 2,102,000원을 2,100만원으로 적었다.
        assert "1만원 = 10,000원" in kr_guardrail
        assert "2,102,000원 is 210.2만원" in kr_guardrail
        assert "2,100만원" in kr_guardrail

    def test_eok_and_jo_magnitudes_are_defined(self, kr_guardrail):
        assert "1억 = 100,000,000원" in kr_guardrail
        assert "1조 = 1,000,000,000,000원" in kr_guardrail

    def test_index_points_and_fx_are_excluded_from_price_scale(self, kr_guardrail):
        assert "KOSPI" in kr_guardrail
        assert "points" in kr_guardrail
        assert "USD/KRW" in kr_guardrail

    def test_a_bidirectional_plausibility_band_is_given(self, kr_guardrail):
        assert "3x" in kr_guardrail
        assert "1/3x" in kr_guardrail


@pytest.mark.unit
class TestKrxTickHint:
    def test_kospi_name_above_500k_gets_the_1000_won_tick(self, kr_guardrail):
        assert "KRX tick for this band (1,000원)" in kr_guardrail

    def test_kosdaq_uses_the_unified_krx_tick_table(self):
        for price, expected in (
            (120_000.0, "100원"),
            (250_000.0, "500원"),
            (600_000.0, "1,000원"),
        ):
            guardrail = build_price_unit_guardrail(KQ_TICKER, "kr", price)
            assert f"KRX tick for this band ({expected})" in guardrail

    def test_mid_priced_kospi_name_gets_its_own_band(self):
        guardrail = build_price_unit_guardrail(KR_TICKER, "kr", 45_000.0)
        assert "KRX tick for this band (50원)" in guardrail


@pytest.mark.unit
class TestGuardrailNeverGoesSilent:
    def test_kr_run_without_a_reference_price_says_the_check_is_off(self):
        guardrail = build_price_unit_guardrail(KR_TICKER, "kr", None)
        assert guardrail.strip()
        assert "OFF for this turn" in guardrail
        # 다음 단계가 앵커를 다시 잡을 수 있도록 형식을 지정해 준다.
        assert "`현재가: N원`" in guardrail
        assert "1만원 = 10,000원" in guardrail

    def test_us_run_without_a_reference_price_says_the_check_is_off(self):
        guardrail = build_price_unit_guardrail(US_TICKER, "us", None)
        assert guardrail.strip()
        assert "OFF for this turn" in guardrail
        assert "`Current Price: $N`" in guardrail

    def test_non_positive_price_is_treated_as_missing(self):
        assert "OFF for this turn" in build_price_unit_guardrail(KR_TICKER, "kr", 0.0)


@pytest.mark.unit
class TestUsGuardrailIsUnchanged:
    def test_us_text_with_a_reference_price_is_byte_identical(self):
        assert (
            build_price_unit_guardrail(US_TICKER, "us", 189.5)
            == US_GUARDRAIL_AT_189_50
        )
