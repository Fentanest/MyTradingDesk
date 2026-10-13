"""마켓 프롬프트는 인쇄되지 않은 호가창을 요구하지 않는다 (감사 P5).

호가 블록은 의도적으로 국장 애널리스트 번들에서 제외됐다(분석 런이 수십 분이라
결정 시점엔 낡은 스냅샷이고, 장 시작 전 실행이면 전 레벨이 0으로 온다). 그런데
프롬프트가 `quote / top-of-book data` 를 계속 요구하고, 규칙 5 는 "빠진 근거를
밝히고 신뢰도를 낮춰라" 라고 해서, 모델이 없는 호가 소스를 결핍 항목으로 열거하고
그 위에 "호가창 10단계가 모두 0" 같은 관찰까지 지어냈다.

미장 번들은 반대로 `orderbook_summary` 를 마이크로구조 블록의 별칭으로 싣는다.
따라서 규칙은 "이 번들엔 호가가 없다"가 아니라 "인쇄된 섹션만 근거로 삼아라"여야
두 시장 모두에서 참이다.
"""

from __future__ import annotations

from .analyst_prompt_render_test_support import render_analyst_prompt


def test_prompt_no_longer_demands_top_of_book_data():
    prompt = render_analyst_prompt("market", "kr")

    assert "quote / top-of-book data" not in prompt


def test_prompt_scopes_reasoning_to_the_sections_it_prints():
    prompt = render_analyst_prompt("market", "kr")

    assert "Reason only about the source sections that appear in this prompt" in prompt
    assert "when no order-book / top-of-book quote section is printed" in prompt
    assert "do not list it among the missing evidence in priority 5" in prompt


def test_kr_bundle_prints_no_orderbook_section_but_us_bundle_does():
    """규칙의 전제를 실측으로 고정: 두 시장의 섹션 구성이 다르다."""
    kr_prompt = render_analyst_prompt("market", "kr")
    us_prompt = render_analyst_prompt("market", "us")

    assert "### Pre-fetched order-book summary" not in kr_prompt
    assert "### Pre-fetched order-book summary" in us_prompt
