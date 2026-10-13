from __future__ import annotations

from tradingagents.agents.analysts.sentiment_analyst import create_sentiment_analyst

from .context_bundle_analysts_test_support import base_state, capture_llm


def test_sentiment_analyst_uses_context_bundle_only():
    captured: dict[str, object] = {}
    llm = capture_llm(captured, "sentiment report")
    state = base_state()
    state["context_bundle"]["analyst_blocks"] = {
        "sentiment": {
            "news_block": "Yahoo style sentiment block",
            "domestic_media_block": "Domestic sentiment block",
            "naver_discussion_block": "Naver board block",
            "thinkpool_discussion_block": "ThinkPool board block",
            "thinkpool_signal_block": "ThinkPool signal block",
            "toss_community_block": "Toss community block",
            "official_disclosures_block": "OpenDART sentiment block",
            "reddit_block": "Reddit block",
        }
    }

    result = create_sentiment_analyst(llm)(state)

    assert result["sentiment_report"] == "sentiment report"
    joined = "\n".join(message.content for message in captured["messages"] if getattr(message, "content", ""))
    assert "Naver board block" in joined
    assert "ThinkPool signal block" in joined
    assert "OpenDART sentiment block" in joined
