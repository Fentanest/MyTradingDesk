from __future__ import annotations

from tradingagents.graph.analyst_execution import ANALYST_NODE_SPECS
from tradingagents.graph.conditional_logic import ConditionalLogic
from tradingagents.graph.setup import GraphSetup

from .graph_setup_test_support import patch_bundle_only_graph_builders


def test_setup_graph_rejects_tool_round_specs(monkeypatch) -> None:
    patch_bundle_only_graph_builders(monkeypatch)

    original_spec = ANALYST_NODE_SPECS["market"]
    monkeypatch.setitem(
        ANALYST_NODE_SPECS,
        "market",
        original_spec.__class__(
            key=original_spec.key,
            agent_node=original_spec.agent_node,
            clear_node=original_spec.clear_node,
            report_key=original_spec.report_key,
            uses_tools=True,
        ),
    )

    setup = GraphSetup(
        quick_thinking_llm=object(),
        deep_thinking_llm=object(),
        conditional_logic=ConditionalLogic(),
    )

    try:
        setup.setup_graph(["market"])
    except ValueError as exc:
        assert "tool-round analysts are not supported" in str(exc)
    else:
        raise AssertionError("expected ValueError for tool-round analysts")
