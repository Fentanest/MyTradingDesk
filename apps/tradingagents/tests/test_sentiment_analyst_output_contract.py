"""감성 프롬프트의 Output 목록은 구조화 스키마와 충돌하면 안 된다 (감사 P13 / S4-07).

이 에이전트는 구조화 출력을 쓰고 `render_sentiment_report` 가 밴드/점수/신뢰도를
결정론적 헤더로 이미 찍는다. 그런데 프롬프트 1번 항목이 본문에서도 같은 값을 다시
쓰라고 요구해, 실제 리포트가 헤더와 동일한 내용을 맨 끝에 한 번 더 인쇄했다
("### 감성 방향: **Mixed** / ### 점수: 4.8/10 / ### 신뢰도: Medium").

또 프롬프트의 방향 어휘는 4티어였지만 `SentimentBand` 는 6티어라, 프롬프트만 읽은
모델은 Mildly Bullish / Mildly Bearish 를 선택지로 인지하지 못했다.
"""

from __future__ import annotations

import pytest

from tradingagents.agents.schemas import SentimentBand

from .analyst_prompt_render_test_support import render_analyst_prompt


@pytest.mark.parametrize("profile", ["kr", "us"])
def test_prompt_defers_band_score_and_confidence_to_the_structured_header(profile):
    prompt = render_analyst_prompt("sentiment", profile)

    assert "returned as separate structured fields" in prompt
    assert "do not restate any of the three anywhere in the report body" in prompt
    # 본문 1번 항목으로 종합 방향을 다시 쓰게 하던 지시는 사라져야 한다.
    assert "1. **Overall sentiment direction**" not in prompt


@pytest.mark.parametrize("profile", ["kr", "us"])
def test_prompt_offers_the_full_six_tier_band_vocabulary(profile):
    prompt = render_analyst_prompt("sentiment", profile)

    for band in SentimentBand:
        assert band.value in prompt


@pytest.mark.parametrize("profile", ["kr", "us"])
def test_body_sections_are_a_five_item_list_starting_at_the_breakdown(profile):
    prompt = render_analyst_prompt("sentiment", profile)
    body = prompt.split("The report body must cover, in order:", 1)[1]

    assert body.index("1. **Source-by-source breakdown**") < body.index(
        "2. **Reliability-weighting table**"
    )
    assert "3. **Divergences, alignments, and key narratives**" in body
    assert "4. **Catalysts and risks**" in body
    assert "5. **Markdown table**" in body
    assert "6. **" not in body
