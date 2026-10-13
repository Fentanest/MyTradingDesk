from __future__ import annotations

from tradingagents.graph.conditional_logic import ConditionalLogic
from tradingagents.graph.setup import GraphSetup

from .graph_setup_test_support import patch_bundle_only_graph_builders


def test_setup_graph_does_not_wire_tool_nodes_for_bundle_only_analysts(monkeypatch) -> None:
    patch_bundle_only_graph_builders(monkeypatch, include_sentiment=True)

    setup = GraphSetup(
        quick_thinking_llm=object(),
        deep_thinking_llm=object(),
        conditional_logic=ConditionalLogic(),
    )

    workflow = setup.setup_graph(["market", "news"])

    assert "Market Analyst" in workflow.nodes
    assert "News Analyst" in workflow.nodes
    assert "tools_market" not in workflow.nodes
    assert "tools_news" not in workflow.nodes
