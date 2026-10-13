from __future__ import annotations

from tradingagents.graph.trading_graph import TradingAgentsGraph


def test_reflect_and_remember_removed():
    assert not hasattr(TradingAgentsGraph, "reflect_and_remember")
