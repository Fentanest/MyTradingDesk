"""펀더멘털 밸류에이션 섹션은 가격 없이 써야 한다 (감사 U6).

펀더멘털 번들에는 주가·시가총액·PER 이 한 건도 없다(있는 건 KRX 상장 메타의
`Listed shares` / `Par value` 뿐). 그런데 Output order 5번이 "Valuation-relevant
implications" 를 필수 항목으로 못 박아, 모델이 "없다"고 쓰는 대신 시가총액을
추정했다 — 실측: "약 200조 원 내외로 추정" (실제 1,294조, 6.5배 오차). 그 환각치가
불 리서처의 PER 논거로 승격됐다("시가총액 200조 원을 가정하면 PER 은 13배").
정확한 시총·PER 은 같은 런의 *마켓* 번들에 들어 있지만 이 에이전트에는 전달되지 않는다.
"""

from __future__ import annotations

import pytest

from .analyst_prompt_render_test_support import render_analyst_prompt


@pytest.mark.parametrize("profile", ["kr", "us"])
def test_prompt_states_the_bundle_carries_no_price_or_market_cap(profile):
    prompt = render_analyst_prompt("fundamentals", profile)

    assert (
        "This bundle carries no share price, no market capitalisation, and no "
        "exchange-published multiple" in prompt
    )


@pytest.mark.parametrize("profile", ["kr", "us"])
def test_prompt_forbids_estimating_a_market_cap_or_multiple(profile):
    prompt = render_analyst_prompt("fundamentals", profile)

    assert (
        "Never estimate, assume, or recall a market capitalisation or a "
        "PER / PBR / EV multiple" in prompt
    )
    assert "약 …로 추정" in prompt
    assert "the market analyst's exchange snapshot is the only source for them" in prompt


@pytest.mark.parametrize("profile", ["kr", "us"])
def test_output_order_marks_the_valuation_item_price_free(profile):
    prompt = render_analyst_prompt("fundamentals", profile)

    assert "5. Valuation-relevant implications (price-free, per rule 6)" in prompt


def test_kr_prompt_points_the_valuation_at_the_share_count_it_actually_has():
    prompt = render_analyst_prompt("fundamentals", "kr")

    assert "work in per-share amounts derived from the printed share count" in prompt
    assert "Listed shares: 712702365" in prompt
