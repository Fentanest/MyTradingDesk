from __future__ import annotations

from .memory_log_legacy_pipeline_test_support import build_legacy_pipeline_graph
from tradingagents.graph.trading_graph import TradingAgentsGraph


def test_full_pipeline_no_regression(tmp_path):
    mock_graph = build_legacy_pipeline_graph(tmp_path)

    TradingAgentsGraph.propagate(mock_graph, "NVDA", "2026-01-10")

    entries = mock_graph.memory_log.load_entries()
    assert len(entries) == 1
    assert entries[0]["ticker"] == "NVDA"
    assert entries[0]["pending"] is True
