from __future__ import annotations

import functools
from unittest.mock import MagicMock

from tradingagents.agents.utils.memory import TradingMemoryLog
from tradingagents.graph.trading_graph import TradingAgentsGraph


def build_legacy_pipeline_graph(tmp_path):
    fake_state = {
        "final_trade_decision": "Rating: Buy\nBuy NVDA.",
        "company_of_interest": "NVDA",
        "trade_date": "2026-01-10",
        "market_report": "",
        "sentiment_report": "",
        "news_report": "",
        "fundamentals_report": "",
        "investment_debate_state": {
            "bull_history": "",
            "bear_history": "",
            "history": "",
            "current_response": "",
            "judge_decision": "",
        },
        "investment_plan": "",
        "trader_investment_plan": "",
        "risk_debate_state": {
            "aggressive_history": "",
            "conservative_history": "",
            "neutral_history": "",
            "history": "",
            "judge_decision": "",
            "current_aggressive_response": "",
            "current_conservative_response": "",
            "current_neutral_response": "",
            "count": 1,
            "latest_speaker": "",
        },
    }
    mock_graph = MagicMock()
    mock_graph.memory_log = TradingMemoryLog({"memory_log_path": str(tmp_path / "mem.md")})
    mock_graph.log_states_dict = {}
    mock_graph.debug = False
    mock_graph.config = {"results_dir": str(tmp_path)}
    mock_graph.graph.invoke.return_value = fake_state
    mock_graph.propagator.create_initial_state.return_value = fake_state
    mock_graph.propagator.get_graph_args.return_value = {}
    mock_graph.signal_processor.process_signal.return_value = "Buy"
    mock_graph._run_graph = functools.partial(TradingAgentsGraph._run_graph, mock_graph)
    # v0.5.0 split state building and decision logging out of _run_graph.
    mock_graph.record_decision = functools.partial(TradingAgentsGraph.record_decision, mock_graph)
    return mock_graph
