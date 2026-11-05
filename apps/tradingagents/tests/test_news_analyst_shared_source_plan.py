"""Capture the actual node's prompt with common source keys; no paid LLM calls."""
import pytest

from tradingagents.agents.analysts.news_analyst import create_news_analyst

from .context_bundle_analysts_test_support import base_state, capture_llm


@pytest.mark.parametrize("market,unplanned", [
    ("kr", "us_macro_regime_block"),
    ("us", "global_wire_news_block"),
])
def test_news_node_renders_planned_common_keys_in_order_without_duplicates(market, unplanned):
    state = base_state()
    state["market_profile"] = market
    state["company_of_interest"] = "005930.KS" if market == "kr" else "AAPL"
    state["context_bundle"]["analyst_blocks"] = {"news": {
        "news_block": "## Company news\nCOMPANY NEWS SENTINEL",
        "official_disclosures_block": "## Official filings\nOFFICIAL FILING SENTINEL",
        "company_catalysts": (
            "## Company news\nCOMPANY NEWS SENTINEL\n\n"
            "## Official filings\nOFFICIAL FILING SENTINEL\n\nUNIQUE CATALYST SENTINEL"
        ),
        "prediction_markets_block": "PREDICTION SENTINEL",
        unplanned: "UNPLANNED SOURCE SENTINEL",
        "unknown_source": "UNKNOWN SOURCE SENTINEL",
    }}
    captured = {}
    result = create_news_analyst(capture_llm(captured, "news report"))(state)
    prompt = "\n".join(str(message.content) for message in captured["messages"])
    assert result["news_report"] == "news report"
    assert prompt.count("COMPANY NEWS SENTINEL") == 1
    assert prompt.count("OFFICIAL FILING SENTINEL") == 1
    assert prompt.count("UNIQUE CATALYST SENTINEL") == 1
    assert prompt.index("COMPANY NEWS SENTINEL") < prompt.index("OFFICIAL FILING SENTINEL")
    assert prompt.index("OFFICIAL FILING SENTINEL") < prompt.index("PREDICTION SENTINEL")
    assert "UNPLANNED SOURCE SENTINEL" not in prompt
    assert "UNKNOWN SOURCE SENTINEL" not in prompt


def test_news_node_prefers_domestic_media_alias_and_preserves_distinct_wire():
    state = base_state()
    state["context_bundle"]["analyst_blocks"] = {"news": {
        "news_block": "OLD NEWS ALIAS",
        "domestic_media_block": "DOMESTIC SENTINEL",
        "global_wire_news_block": "WIRE SENTINEL",
    }}
    captured = {}
    create_news_analyst(capture_llm(captured, "news report"))(state)
    prompt = "\n".join(str(message.content) for message in captured["messages"])
    assert "OLD NEWS ALIAS" not in prompt
    assert prompt.index("DOMESTIC SENTINEL") < prompt.index("WIRE SENTINEL")
