from __future__ import annotations

from tradingagents.doc_sync_registry import PROMPT_DOC_SYNC_REGISTRY


def test_prompt_doc_sync_registry_covers_primary_prompt_modules():
    expected_keys = {
        "market_analyst",
        "sentiment_analyst",
        "news_analyst",
        "fundamentals_analyst",
        "bull_researcher",
        "bear_researcher",
        "research_manager",
        "trader",
        "aggressive_debator",
        "conservative_debator",
        "neutral_debator",
        "portfolio_manager",
        "reflection_prompt",
    }

    assert expected_keys == {entry.key for entry in PROMPT_DOC_SYNC_REGISTRY}
