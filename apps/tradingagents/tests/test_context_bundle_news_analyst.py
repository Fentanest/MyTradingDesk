from __future__ import annotations

from tradingagents.agents.analysts.news_analyst import create_news_analyst

from .context_bundle_analysts_test_support import base_state, capture_llm


def test_news_analyst_uses_context_bundle_only():
    captured: dict[str, object] = {}
    llm = capture_llm(captured, "news report")
    state = base_state()
    state["context_bundle"]["analyst_blocks"] = {
        "news": {
            "official_disclosures_block": "OpenDART filing",
            "domestic_media_block": "Naver headline",
            "policy_feed_block": "BOK policy",
            "insider_activity_block": "Insider buy",
            "thinkpool_signal_block": "ThinkPool issue",
            "company_catalysts": "Direct product catalyst",
            "sector_catalysts": "Memory upcycle",
            "macro_catalysts": "KRW softer",
            "broad_risks": "Risk-off broad market",
        }
    }

    result = create_news_analyst(llm)(state)

    assert result["news_report"] == "news report"
    joined = "\n".join(message.content for message in captured["messages"] if getattr(message, "content", ""))
    assert "OpenDART filing" in joined
    assert "Direct product catalyst" in joined
    assert "Memory upcycle" in joined
