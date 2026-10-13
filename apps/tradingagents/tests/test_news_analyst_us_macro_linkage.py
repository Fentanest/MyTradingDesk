"""국장 뉴스 분석가에 주입되는 US→KR 매크로 링키지 블록/추론 지시 가드.

이 포크의 뉴스 분석가는 live tool 을 바인딩하지 않으므로, 미국 매크로와 국장
지표의 정렬 시계열·상관/베타/민감도는 context-service 번들
(`analyst_blocks.news.us_macro_linkage_block`)로만 들어온다. 여기서는
- KR 경로에서 블록과 추론 지시가 실제로 프롬프트에 실리는지
- 미장(US) 경로에는 절대 실리지 않고 출력이 기존과 동일한지
- 번들에 키가 없을 때 플레이스홀더로 degrade 하면서도 프롬프트가 조립되는지
를 확인한다.
"""

from __future__ import annotations

from tradingagents.agents.analysts.news_analyst import create_news_analyst

from .context_bundle_analysts_test_support import base_state, capture_llm

LINKAGE_TEXT = "US 10y 4.35% | KOSPI beta -0.82 | rolling corr n=60"

# KR 전용으로만 나가야 하는 규칙 7~11 의 지문 조각.
KR_ONLY_RULE_MARKERS = (
    "7. The US→KR macro linkage snapshot is not a news summary",
    "8. Reason historically from what the block actually prints",
    "9. Before applying any macro transmission to this name",
    "10. Respect the statistical limits of the block",
    "11. If the US→KR macro linkage snapshot is a placeholder",
)


def _system_message(state: dict[str, object]) -> str:
    captured: dict[str, object] = {}
    llm = capture_llm(captured, "news report")

    result = create_news_analyst(llm)(state)

    assert result["news_report"] == "news report"
    return "\n".join(
        message.content
        for message in captured["messages"]
        if getattr(message, "content", "")
    )


def _kr_state(news_block: dict[str, object] | None = None) -> dict[str, object]:
    state = base_state()
    state["context_bundle"]["analyst_blocks"] = {"news": dict(news_block or {})}
    return state


def _us_state(news_block: dict[str, object] | None = None) -> dict[str, object]:
    state = _kr_state(news_block)
    state["market_profile"] = "us"
    state["company_of_interest"] = "NVDA"
    state["messages"] = [("human", "NVDA")]
    return state


def test_kr_prompt_carries_linkage_block_and_inference_rules():
    joined = _system_message(_kr_state({"us_macro_linkage_block": LINKAGE_TEXT}))

    assert "### Pre-fetched US→KR macro linkage snapshot" in joined
    assert "code-computed correlation / beta / sensitivity" in joined
    assert LINKAGE_TEXT in joined
    for marker in KR_ONLY_RULE_MARKERS:
        assert marker in joined


def test_kr_prompt_states_hallucination_and_exposure_guards():
    joined = _system_message(_kr_state({"us_macro_linkage_block": LINKAGE_TEXT}))

    # 환각 방지: 없는 수치 창작 금지 / 상관은 인과가 아님 / 표본 작으면 신뢰도 하향
    assert "Never invent a correlation, beta, sensitivity, or lag value" in joined
    assert "correlation is not causation" in joined
    assert "small sample size (low n)" in joined
    # 채널 노출 판단을 먼저 하게 하는 지시
    assert "judge whether the ticker is genuinely exposed to the channel" in joined
    # 블록에 없는 계열을 진술하라고 시키면 안 된다(외국인 수급 데이터는 링키지 블록에 없다).
    assert "foreign flows" not in joined
    assert "carries no foreign-flow" in joined
    # 상관/베타가 존재하지 않는 월별·커브 계열에 대해 통계를 요구하지 않는지
    assert "carry no correlation or beta" in joined
    # 금리 베타는 +100bp 기준이라 그대로 인용하면 일간 영향을 10배로 과장한다.
    assert "rescale it to a realistic daily move" in joined
    assert "overstates it roughly tenfold" in joined
    assert "domestic-demand, utility, telecom, and regulated names are far less so" in joined
    # 과거 국면 -> 현재 국면 추론 지시
    # 규칙 8 은 블록이 실제로 인쇄하는 것(최근 롤링값 / 롤링 범위 / 전체창 값)만
    # 요구해야 한다. 블록에 없는 "국면 구분"을 고르라고 하면 그 자체가 환각 유도문이 된다.
    assert "Place the latest reading inside that historical range" in joined
    assert "Do not claim a named historical episode or a regime split" in joined


def test_us_prompt_never_mentions_the_linkage_block():
    joined = _system_message(_us_state({"us_macro_linkage_block": LINKAGE_TEXT}))

    assert "macro linkage snapshot" not in joined
    assert LINKAGE_TEXT not in joined
    for marker in KR_ONLY_RULE_MARKERS:
        assert marker not in joined


def test_us_analysis_rules_end_at_forward_signal_rule_six():
    """미장 경로는 규칙 6 뒤에 KR 전용 규칙 없이 공용 블록만 이어져야 한다.

    원래는 규칙 6 바로 뒤가 `Output order` 였다. 감사 U1(지수 포인트를 종목
    매수단가로 옮겨 적는 사고) 수정으로 두 시장 공통의 `Price-level discipline`
    블록이 그 사이에 들어왔다 — 뉴스 번들에 종목 가격이 없는 것은 국장·미장이
    같으므로 KR 게이팅 대상이 아니다. 가드의 목적(규칙 7~11 의 KR 전용성)은
    `test_us_prompt_never_mentions_the_linkage_block` 이 그대로 지킨다.
    """
    joined = _system_message(_us_state())

    assert "6. Treat Fed prediction markets and Fed Funds futures as two separate forward-looking signals." in joined
    assert "The ZQ block is a monthly term structure" in joined
    assert "\n\nPrice-level discipline:\n" in joined
    assert "\n\nOutput order:\n1. Direct ticker catalysts" in joined


def test_kr_prompt_degrades_to_placeholder_when_key_missing():
    joined = _system_message(_kr_state({"company_catalysts": "Direct product catalyst"}))

    assert (
        "Context-service did not provide a US→KR macro linkage snapshot." in joined
    )
    # 플레이스홀더여도 프롬프트 자체는 그대로 조립돼야 한다.
    assert "### Pre-fetched US→KR macro linkage snapshot" in joined
    assert "Direct product catalyst" in joined
    assert "Output order:" in joined
    for marker in KR_ONLY_RULE_MARKERS:
        assert marker in joined


def test_kr_prompt_still_assembles_on_the_adapter_unavailable_marker():
    """실전에서는 키가 늘 존재하고 값이 `<US-KR macro linkage unavailable: ...>` 로 온다.

    이 값은 truthy 라 `or` 폴백을 타지 않으므로, 키 부재 케이스만으로는
    규칙 11 의 degrade 경로가 한 번도 실행되지 않는다.
    """
    marker = "<US-KR macro linkage unavailable: RequestException>"
    joined = _system_message(_kr_state({"us_macro_linkage_block": marker}))

    assert marker in joined
    assert "### Pre-fetched US→KR macro linkage snapshot" in joined
    # 규칙 11 이 이 형태를 알아볼 수 있어야 한다.
    assert "reports that its data was unavailable" in joined
    assert "Output order:" in joined
