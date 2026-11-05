"""시장 애널리스트는 지수 컨텍스트를 받아 귀속 판단에 쓴다.

블록만 실어두면 모델이 안 쓴다. 섹션 인쇄와 "무엇에 쓰라"는 규칙이 함께 있어야
종목 급락을 시스템적/업종/종목고유로 가를 수 있다.
"""

from __future__ import annotations

from tradingagents.agents.analysts.market_analyst import create_market_analyst

from .context_bundle_analysts_test_support import base_state, capture_llm

INDEX_BLOCK = "## KR index context\n- 코스피: 6,516.27 (-11.18%)\n- KRX 반도체: -13.92%"


def _market_prompt(market_blocks: dict[str, str], *, market_profile: str = "kr") -> str:
    captured: dict[str, object] = {}
    llm = capture_llm(captured, "market report")
    state = base_state()
    state["market_profile"] = market_profile
    state["asset_type"] = "stock"
    state["context_bundle"]["analyst_blocks"] = {"market": market_blocks}

    create_market_analyst(llm)(state)

    return "\n".join(
        message.content
        for message in captured["messages"]
        if getattr(message, "content", "")
    )


def test_index_block_is_printed_for_kr_equities():
    joined = _market_prompt({"index_context_block": INDEX_BLOCK})

    assert INDEX_BLOCK in joined
    assert "Pre-fetched index context (benchmark, sector index, SOX)" in joined


def test_attribution_rule_is_present():
    joined = _market_prompt({"index_context_block": INDEX_BLOCK})

    assert "how much of the move looks systematic" in joined
    assert "do not call a move idiosyncratic without checking" in joined


def test_missing_index_context_has_no_inapplicable_section():
    joined = _market_prompt({"official_snapshot_block": "snapshot"})

    assert "Pre-fetched index context" not in joined
    assert "No index context (benchmark / sector) was supplied." not in joined


def test_us_path_consumes_the_same_supplied_index_context():
    joined = _market_prompt({"index_context_block": INDEX_BLOCK}, market_profile="us")

    assert "Pre-fetched index context" in joined
    assert joined.count(INDEX_BLOCK) == 1
