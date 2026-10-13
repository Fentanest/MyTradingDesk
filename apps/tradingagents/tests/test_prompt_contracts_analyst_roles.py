from __future__ import annotations

from .prompt_contracts_test_support import read_source


def test_analyst_prompt_contracts_keep_role_specific_improvements():
    market_source = read_source("tradingagents", "agents", "analysts", "market_analyst.py")
    news_source = read_source("tradingagents", "agents", "analysts", "news_analyst.py")
    sentiment_source = read_source(
        "tradingagents",
        "agents",
        "analysts",
        "sentiment_analyst.py",
    )
    fundamentals_source = read_source(
        "tradingagents",
        "agents",
        "analysts",
        "fundamentals_analyst.py",
    )

    assert "prioritize those signals over generic indicator commentary" in market_source
    assert "Actionable setup, invalidation level, and monitoring signal" in market_source

    assert "its sector, and only then the broader macro environment" in news_source
    assert "Do not assume access to live external fetches beyond the supplied bundle" in news_source
    assert "Context-service direct ticker catalyst summary" in news_source

    assert "Use an explicit source hierarchy" in sentiment_source
    assert "Assign reliability tiers explicitly" in sentiment_source
    assert "Past sentiment is not predictive" in sentiment_source

    assert "Context-service QoQ change summary" in fundamentals_source
    assert "Context-service YoY change summary" in fundamentals_source
    assert "prior quarter and the prior-year period" in fundamentals_source
    assert (
        "Separate hard financial line items from management narrative and broker interpretation"
        in fundamentals_source
    )

