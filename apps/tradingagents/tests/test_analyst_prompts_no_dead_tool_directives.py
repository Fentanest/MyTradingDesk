"""이 포크의 애널리스트에는 도구가 바인딩되지 않는다 (감사 P14 / S4-13 / F9 / U7).

`GraphSetup` 이 `spec.uses_tools=True` 를 `ValueError` 로 거부하므로 애널리스트는
번들만 읽는 단발 호출이다. 그런데 프롬프트는 "tool-call date ranges" 를 말하면서
같은 메시지에서 "Do not assume access to live external fetches" 라고도 해서, 한
프롬프트가 도구 존재 여부를 서로 다르게 전제했다. 그 결과 모델이 "원문이 공란이라
추가 확인이 필요합니다" 처럼 일어날 수 없는 후속 조회로 판단을 유예했다.

같은 줄이 번들의 시간 구조도 뭉갰다 — 거래소 스냅샷/일봉/수급/공시의 as-of 가 모두
다른데 하나의 'now' 로 취급하라고 했다.
"""

from __future__ import annotations

import pytest

from .analyst_prompt_render_test_support import ALL_ANALYSTS, render_analyst_prompt


@pytest.mark.parametrize("analyst", ALL_ANALYSTS)
@pytest.mark.parametrize("profile", ["kr", "us"])
def test_analyst_prompt_has_no_tool_call_directive(analyst, profile):
    prompt = render_analyst_prompt(analyst, profile)

    assert "tool-call date ranges" not in prompt
    assert "No tools are bound in this run" in prompt
    assert "no retrieval step follows it" in prompt


@pytest.mark.parametrize("analyst", ALL_ANALYSTS)
@pytest.mark.parametrize("profile", ["kr", "us"])
def test_analyst_prompt_states_the_bundle_is_not_one_timestamp(analyst, profile):
    prompt = render_analyst_prompt(analyst, profile)

    assert "not all as of the same moment" in prompt
    assert "quote the as-of date whenever a block prints one" in prompt
    # 미래 일자 항목을 이미 실현된 사건으로 인용하지 못하게 한다.
    assert "next-day dateline rather than an already-realised event" in prompt


def test_market_prompt_forbids_current_session_momentum_claims():
    """번들에 분봉이 없으므로 '현재 세션 모멘텀' 서술 자체가 근거 없는 진술이다."""
    prompt = render_analyst_prompt("market", "kr")

    assert "No intraday bars are supplied" in prompt
    assert "do not describe current-session momentum" in prompt
