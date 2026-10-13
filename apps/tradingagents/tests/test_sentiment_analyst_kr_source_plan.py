"""국장 감성 프롬프트는 KR 수집 계획에 있는 소스만 인쇄한다 (감사 F6 / P12).

`kr_builder` 가 만드는 sentiment 딕셔너리에는 `reddit_block` 키 자체가 없다.
그래서 국장 프롬프트는 매 런마다 Reddit 섹션을 "Context-service did not provide
Reddit sentiment." 플레이스홀더로 인쇄한 뒤, 규칙과 출력 항목으로 그 소스에 대한
판독을 요구했다. 결과적으로 리포트는 존재할 수 없는 소스에 한 절을 소비하고
("### 1.7 Reddit ... 데이터 없음"), 그 부재를 근거로 종합 신뢰도를 깎았다.

도입부의 "three complementary data sources" 는 미장 템플릿에서 복사된 잔재로,
KR 이 실제로 인쇄하는 소스 수와 맞지 않아 신뢰도 판정 기준 자체를 무너뜨렸다.
"""

from __future__ import annotations

from .analyst_prompt_render_test_support import render_analyst_prompt


def test_kr_prompt_prints_no_reddit_section():
    prompt = render_analyst_prompt("sentiment", "kr")

    assert "<start_of_reddit>" not in prompt
    assert "Reddit" not in prompt


def test_kr_prompt_does_not_claim_a_fixed_source_count():
    prompt = render_analyst_prompt("sentiment", "kr")

    assert "three complementary data sources" not in prompt
    assert "Only the source sections printed below exist for this market" in prompt
    assert "never count it as a missing data point when you set confidence" in prompt


def test_kr_best_practice_rules_are_renumbered_without_gaps():
    prompt = render_analyst_prompt("sentiment", "kr")

    for number in range(1, 12):
        assert f"\n{number}. **" in prompt
    assert "\n12. **" not in prompt
    # 소스 위계 규칙에서도 Reddit 이 빠져야 한다.
    assert "Naver 종토방 / Toss chatter as retail-noise barometers" in prompt


def test_kr_output_breakdown_lists_opendart_and_drops_reddit():
    prompt = render_analyst_prompt("sentiment", "kr")

    assert "ThinkPool issue-report snapshot / Toss / OpenDART disclosures" in prompt
    assert "Cover only the sections actually printed above" in prompt


def test_us_prompt_keeps_its_own_three_source_plan():
    """미장은 news / StockTwits / Reddit 3종이 실제 수집 계획이므로 그대로 둔다."""
    prompt = render_analyst_prompt("sentiment", "us")

    assert "three complementary data sources" in prompt
    assert "<start_of_stocktwits>" in prompt
    assert "<start_of_reddit>" in prompt
