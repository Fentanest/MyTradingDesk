"""Regression tests for MiniMax structured-output dispatch quirks."""

import pytest

from .minimax_test_support import PickAction, build_minimax_client, get_bound_kwargs


@pytest.mark.unit
class TestMinimaxStructuredOutputDispatch:
    def test_m2_7_suppresses_tool_choice(self):
        bound = build_minimax_client("MiniMax-M2.7").with_structured_output(
            PickAction
        )
        kwargs = get_bound_kwargs(bound)
        assert kwargs.get("tool_choice") is None or "tool_choice" not in kwargs

    def test_m2_7_highspeed_suppresses_tool_choice(self):
        bound = build_minimax_client("MiniMax-M2.7-highspeed").with_structured_output(
            PickAction
        )
        kwargs = get_bound_kwargs(bound)
        assert kwargs.get("tool_choice") is None or "tool_choice" not in kwargs

    def test_schema_still_bound_as_tool(self):
        bound = build_minimax_client("MiniMax-M2.7").with_structured_output(
            PickAction
        )
        tools = get_bound_kwargs(bound).get("tools", [])
        assert any(
            tool.get("function", {}).get("name") == "PickAction"
            for tool in tools
        ), f"schema not bound: {tools}"
