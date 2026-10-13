"""애널리스트 4종은 매매 판정을 내려선 안 된다 (감사 F1 / P1 / S4-05).

업스트림에서 `FINAL TRANSACTION PROPOSAL … so the team knows to stop` 는 tool
라운드 루프를 끊는 제어 신호였다. 이 포크는 `GraphSetup` 이 `uses_tools` spec 을
거부해 애널리스트를 단발 호출로 돌리므로 멈출 루프가 없고, 남은 효과는 애널리스트
에게 BUY/HOLD/SELL 판결을 부추기는 것뿐이었다. 실제로 뉴스 애널리스트가 HOLD 를
냈고 같은 런의 트레이더는 BUY 여서, 한 리포트 안에 상충하는 판정이 공존했다.
애널리스트 리포트는 리서처·리스크 토론자·PM 프롬프트에 원문 그대로 실리므로
그 판정이 토론 전체를 앵커링한다.
"""

from __future__ import annotations

import pytest

from .analyst_prompt_render_test_support import ALL_ANALYSTS, render_analyst_prompt


@pytest.mark.parametrize("analyst", ALL_ANALYSTS)
@pytest.mark.parametrize("profile", ["kr", "us"])
def test_analyst_prompt_never_asks_for_a_stop_signal_verdict(analyst, profile):
    prompt = render_analyst_prompt(analyst, profile)

    assert "so the team knows to stop" not in prompt
    assert "prefix your response with FINAL TRANSACTION PROPOSAL" not in prompt


@pytest.mark.parametrize("analyst", ALL_ANALYSTS)
@pytest.mark.parametrize("profile", ["kr", "us"])
def test_analyst_prompt_hands_the_decision_to_trader_and_pm(analyst, profile):
    prompt = render_analyst_prompt(analyst, profile)

    assert "You are an analyst, not a decision maker" in prompt
    assert "the Trader owns the Buy / Hold / Sell call" in prompt
    assert "the Portfolio Manager owns the final position rating" in prompt
    assert "Never emit a FINAL TRANSACTION PROPOSAL line" in prompt
    assert "never prescribe a position size or an entry plan" in prompt
