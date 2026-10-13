from __future__ import annotations


def build_runtime_artifact_final_state():
    return {
        "company_of_interest": "NVDA",
        "market_report": "market body",
        "news_report": "news body",
        "investment_plan": "**Recommendation**: BUY",
        "trader_investment_plan": "**Action**: BUY\n**Entry Price**: 100\n**Stop Loss**: 90",
        "final_trade_decision": "**Rating**: BUY\n**Price Target**: 120",
        "investment_debate_state": {"history": "debate history"},
        "risk_debate_state": {"history": "risk history"},
    }
