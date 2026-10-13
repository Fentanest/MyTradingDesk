from __future__ import annotations

from tradingagents.web.runtime_execution import build_final_individual_updates


def test_execution_helper_builds_final_individual_updates_from_final_state():
    final_state = {
        "market_report": "market body",
        "sentiment_report": "sentiment body",
        "news_report": "news body",
        "fundamentals_report": "fund body",
        "investment_plan": "invest plan",
        "trader_investment_plan": "trader plan",
        "final_trade_decision": "BUY",
    }

    assert build_final_individual_updates(final_state) == {
        "market_analyst": "market body",
        "sentiment_analyst": "sentiment body",
        "news_analyst": "news body",
        "fundamentals_analyst": "fund body",
        "research_manager": "invest plan",
        "trader": "trader plan",
        "portfolio_manager": "BUY",
    }
