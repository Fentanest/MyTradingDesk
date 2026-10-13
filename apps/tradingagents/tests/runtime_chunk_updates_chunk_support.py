from __future__ import annotations


def build_runtime_chunk_payload():
    return {
        "market_report": "market body",
        "investment_debate_state": {
            "bull_history": "bull body",
            "bear_history": "bear body",
            "judge_decision": "research call",
            "history": "debate timeline",
        },
        "trader_investment_plan": "trader plan",
        "risk_debate_state": {
            "aggressive_history": "agg body",
            "conservative_history": "con body",
            "neutral_history": "neu body",
            "judge_decision": "pm call",
            "history": "risk timeline",
        },
    }
