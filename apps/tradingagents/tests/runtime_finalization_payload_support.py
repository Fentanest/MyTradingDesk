from __future__ import annotations


def build_runtime_finalization_payload():
    return {
        "market_report": "market body",
        "news_report": "news body",
        "investment_plan": "invest plan",
        "trader_investment_plan": "trader plan",
        "final_trade_decision": "BUY",
        "investment_debate_state": {"history": "debate history"},
        "risk_debate_state": {"history": "risk history"},
    }
