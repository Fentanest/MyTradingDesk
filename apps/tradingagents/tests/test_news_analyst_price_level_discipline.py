"""뉴스 프롬프트의 단위/가격 규율 (감사 U1 / P11).

뉴스 번들에는 이 종목의 가격이 단 한 건도 없다. 그런데 KR 경로는
`us_macro_linkage_block` 으로 KOSPI 지수 레벨(6,516.27 등)을 프롬프트에 넣고,
프롬프트는 "actionable insights" 를 요구한다. 앵커가 없으니 모델은 자기가 가진
유일한 4자리 숫자를 종목 매수단가로 옮겼다 — 실측 사고: 실제 주가 1,816,000원인
종목에 "6,500원선 초반대에서 분할 매수".

애널리스트에는 `build_price_unit_guardrail` / `sanitize_decision_price_units` 가
붙지 않으므로(트레이더·RM·PM 전용) 이 프롬프트 지시가 유일한 방어선이다.
"""

from __future__ import annotations

import pytest

from .analyst_prompt_render_test_support import render_analyst_prompt


@pytest.mark.parametrize("profile", ["kr", "us"])
def test_news_prompt_declares_it_has_no_price_series(profile):
    prompt = render_analyst_prompt("news", profile)

    assert "Price-level discipline:" in prompt
    assert "This bundle contains no price series for the instrument" in prompt


@pytest.mark.parametrize("profile", ["kr", "us"])
def test_news_prompt_forbids_reusing_index_points_as_share_prices(profile):
    prompt = render_analyst_prompt("news", profile)

    assert "are market-wide readings, not share prices" in prompt
    assert (
        "never restate one as an entry, target, stop, or support level for this ticker"
        in prompt
    )
    assert "never attach 원 or $ to a point value" in prompt


@pytest.mark.parametrize("profile", ["kr", "us"])
def test_news_prompt_routes_absolute_levels_to_market_analyst_and_trader(profile):
    prompt = render_analyst_prompt("news", profile)

    assert "express any trading idea as a condition" in prompt
    assert (
        "leave every absolute price level to the market analyst and the trader" in prompt
    )


def test_kr_prompt_still_injects_the_index_levels_the_rule_guards_against():
    """규칙의 전제 확인 — 지수 레벨은 여전히 프롬프트에 실린다(제거가 아니라 규율이 답)."""
    prompt = render_analyst_prompt("news", "kr")

    assert "6,516.27" in prompt
