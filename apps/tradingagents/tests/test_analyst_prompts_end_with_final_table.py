"""'최종 표' 계약은 한 번만, 그리고 진짜 마지막이어야 한다 (감사 S4-08).

애널리스트 3종의 시스템 메시지에는 "출력 순서의 마지막 항목 = 최종 표" 지시와,
그 뒤에 다시 붙는 "리포트 끝에 표를 덧붙여라" 지시가 공존했다. 두 지시는 표의
내용도 다르게 규정해서(전자는 열까지 지정, 후자는 그냥 "key points"), 모델은
"순서표 1개 + 마지막에 뭔가 더"로 읽었다. 실제 리포트 셋 다 최종 표 뒤에 섹션이
더 붙었고, 뉴스는 그 자리에 매매 지시와 HOLD 판정까지 넣었다.
"""

from __future__ import annotations

import pytest

from .analyst_prompt_render_test_support import render_analyst_prompt

TABLE_OWNERS = ("market", "news", "fundamentals")


@pytest.mark.parametrize("analyst", TABLE_OWNERS)
@pytest.mark.parametrize("profile", ["kr", "us"])
def test_no_second_conflicting_table_instruction(analyst, profile):
    prompt = render_analyst_prompt(analyst, profile)

    assert "Make sure to append a Markdown table at the end of the report" not in prompt
    assert prompt.count("The report must end with this table") == 1


@pytest.mark.parametrize("profile", ["kr", "us"])
def test_market_final_table_declares_its_columns(profile):
    prompt = render_analyst_prompt("market", profile)

    assert "(columns: signal, evidence, direction, confidence)" in prompt
    assert "do not add any section, summary, or commentary after it" in prompt


@pytest.mark.parametrize("profile", ["kr", "us"])
def test_news_final_table_blocks_a_trailing_trade_recommendation(profile):
    prompt = render_analyst_prompt("news", profile)

    assert "do not add any section, summary, or trade recommendation after it" in prompt
