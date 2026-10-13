"""Reference-price extraction must survive the market report's prose style.

When it returns ``None`` the whole unit guardrail switches off, so a phrasing
the regex misses is a silent loss of safety. The Korean output language means
US reports are written in Korean too, which used to make the US track return
``None`` on every run.
"""

from __future__ import annotations

import pytest

from tradingagents.agents.utils.agent_utils import (
    extract_reference_price_from_market_report as extract,
)


@pytest.mark.unit
class TestKoreanEquityPhrasings:
    @pytest.mark.parametrize(
        "report",
        [
            "- **현재가 1,816,000원**은 52주 최고가 대비 39.2% 하락했습니다.",
            "현재가(1,816,000) < SMA5(1,832,000)",
            "현재가 181.6만원",
            "현재 주가는 약 181.6만원입니다.",
            "현재 가격: 1,816,000원",
            "기준가: 1,816,000원",
            "현재 종가 1,816,000 원",
        ],
    )
    def test_common_phrasings_all_resolve_to_the_same_price(self, report):
        assert extract(report) == 1_816_000.0

    def test_manwon_and_won_in_one_report_agree(self):
        report = "현재 주가 181.6만원 수준이며, 정확히는 현재가 1,816,000원입니다."
        assert extract(report) == 1_816_000.0


@pytest.mark.unit
class TestUsEquityPhrasingsInKorean:
    @pytest.mark.parametrize(
        "report",
        [
            "- **현재가 $189.50**은 52주 최고가 대비 하락한 수준입니다.",
            "현재 주가 189.50달러",
            "현재가: 189.50 USD",
            "Current Price: $189.50",
            "- 마지막 종가(Last close): 189.50",
        ],
    )
    def test_us_reports_written_in_korean_still_yield_a_reference(self, report):
        assert extract(report) == 189.5

    def test_krw_aside_in_a_us_report_is_not_mistaken_for_the_price(self):
        report = "현재가 $189.50 (약 26만원)"
        assert extract(report, market_profile="us") == 189.5
        assert extract(report) == 189.5


@pytest.mark.unit
class TestExtractorDoesNotInventPrices:
    @pytest.mark.parametrize(
        "report",
        [
            "현재가는 52주 최고가 대비 39.2% 하락",
            "현재가 대비 +71% 상승 여력",
            "현재 주가가 실적 호조를 이미 상당 부분 반영.",
            "",
        ],
    )
    def test_percentage_prose_never_becomes_a_reference_price(self, report):
        assert extract(report) is None

    def test_profile_hint_narrows_the_currency(self):
        assert extract("현재가 1,816,000원", market_profile="us") is None
        assert extract("현재가 $189.50", market_profile="kr") is None

    def test_unknown_profile_hint_falls_back_to_trying_everything(self):
        assert extract("현재가 1,816,000원", market_profile="auto") == 1_816_000.0
