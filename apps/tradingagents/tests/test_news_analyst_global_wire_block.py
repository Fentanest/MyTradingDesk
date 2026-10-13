"""뉴스 애널리스트는 해외 와이어를 국내 매체와 별도 섹션으로 읽는다.

국내 매체와 영문 와이어는 같은 실적을 반대로 프레이밍한다(실측 000660.KS:
국내 "사상 최대 실적" vs 로이터 "misses forecasts"). 두 블록이 한 섹션으로
합쳐지거나 와이어가 아예 인쇄되지 않으면 그 대비가 프롬프트에서 사라진다.
"""

from __future__ import annotations

from tradingagents.agents.analysts.news_analyst import create_news_analyst

from .context_bundle_analysts_test_support import base_state, capture_llm

DOMESTIC = "국내: SK하이닉스 2분기 영업익 60조, 사상 최대 실적"
WIRE = "Wire: SK Hynix posts sixfold rise in Q2 profit, misses forecasts"


def _news_prompt(news_blocks: dict[str, str]) -> str:
    captured: dict[str, object] = {}
    llm = capture_llm(captured, "news report")
    state = base_state()
    state["market_profile"] = "kr"
    state["context_bundle"]["analyst_blocks"] = {"news": news_blocks}

    create_news_analyst(llm)(state)

    return "\n".join(
        message.content
        for message in captured["messages"]
        if getattr(message, "content", "")
    )


def test_global_wire_block_is_printed_alongside_domestic_media():
    joined = _news_prompt(
        {
            "domestic_media_block": DOMESTIC,
            "global_wire_news_block": WIRE,
        }
    )

    assert DOMESTIC in joined
    assert WIRE in joined
    # 각자 자기 섹션 제목을 달고 나와야 대비가 읽힌다.
    assert "Pre-fetched domestic media snapshot" in joined
    assert "Pre-fetched global wire snapshot" in joined


def test_missing_wire_is_called_out_rather_than_silently_dropped():
    joined = _news_prompt({"domestic_media_block": DOMESTIC})

    assert "did not provide a global wire snapshot" in joined


def test_kr_rules_tell_the_model_to_treat_divergence_as_signal():
    joined = _news_prompt(
        {
            "domestic_media_block": DOMESTIC,
            "global_wire_news_block": WIRE,
        }
    )

    assert "treat any divergence as a first-class signal" in joined


def test_us_path_does_not_print_the_kr_only_wire_section():
    """미장 경로는 종전 그대로여야 한다 — 와이어 섹션은 국장 전용이다."""
    captured: dict[str, object] = {}
    llm = capture_llm(captured, "news report")
    state = base_state()
    state["market_profile"] = "us"
    state["context_bundle"]["analyst_blocks"] = {
        "news": {"global_wire_news_block": WIRE, "company_catalysts": "catalyst"}
    }

    create_news_analyst(llm)(state)

    joined = "\n".join(
        message.content
        for message in captured["messages"]
        if getattr(message, "content", "")
    )
    assert "Pre-fetched global wire snapshot" not in joined
