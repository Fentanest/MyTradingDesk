"""국장 심리 애널리스트의 "Yahoo Finance ticker news" 자리는 해외 와이어가 채운다.

종전에는 국장 번들이 `news_block` 을 `domestic_media_block` 의 별칭으로만
내려줘서, 이 자리에 "국장에는 별도 Yahoo/글로벌 스트림이 없다"는 플레이스홀더가
박혔다. 그 문구가 그대로 보고서의 신뢰도 가중표에 "Yahoo Finance 뉴스 / N/A /
별도 스트림 없음" 으로 찍혔는데, 실제로는 야후에 해당 티커 기사가 10건 있었다.
"""

from __future__ import annotations

from tradingagents.agents.analysts.sentiment_analyst import create_sentiment_analyst

from .context_bundle_analysts_test_support import base_state, capture_llm

DOMESTIC = "국내: SK하이닉스 2분기 영업익 60조, 사상 최대 실적"
WIRE = "Wire: SK Hynix posts sixfold rise in Q2 profit, misses forecasts"

NO_SEPARATE_STREAM = "did not supply a separate Yahoo/global news stream"


def _sentiment_prompt(sentiment_blocks: dict[str, object]) -> str:
    captured: dict[str, object] = {}
    llm = capture_llm(captured, "sentiment report")
    state = base_state()
    state["market_profile"] = "kr"
    state["context_bundle"]["analyst_blocks"] = {"sentiment": sentiment_blocks}

    create_sentiment_analyst(llm)(state)

    return "\n".join(
        message.content
        for message in captured["messages"]
        if getattr(message, "content", "")
    )


def test_wire_fills_the_yahoo_slot_instead_of_the_placeholder():
    joined = _sentiment_prompt(
        {
            "news_block": DOMESTIC,
            "domestic_media_block": DOMESTIC,
            "global_wire_news_block": WIRE,
        }
    )

    assert WIRE in joined
    assert NO_SEPARATE_STREAM not in joined


def test_placeholder_still_guards_double_counting_when_wire_is_absent():
    """와이어가 없으면 종전 동작 유지 — 같은 네이버 묶음이 두 출처로 계상되면 안 된다."""
    joined = _sentiment_prompt(
        {
            "news_block": DOMESTIC,
            "domestic_media_block": DOMESTIC,
        }
    )

    assert NO_SEPARATE_STREAM in joined
    assert joined.count(DOMESTIC) == 1
