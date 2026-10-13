"""MiniMax capability-table regressions for tool-choice support."""

import pytest

from tradingagents.llm_clients.capabilities import get_capabilities


@pytest.mark.unit
class TestMinimaxToolChoiceSupport:
    """MiniMax M2.x models reject langchain's function-spec dict tool_choice
    (official API enum: none/auto only).
    """

    def test_m2_7_rejects_tool_choice(self):
        caps = get_capabilities("MiniMax-M2.7")
        assert caps.supports_tool_choice is False
        assert caps.supports_json_mode is False

    def test_m2_7_highspeed_rejects_tool_choice(self):
        assert get_capabilities("MiniMax-M2.7-highspeed").supports_tool_choice is False

    def test_m2_1_rejects_tool_choice(self):
        assert get_capabilities("MiniMax-M2.1").supports_tool_choice is False

    def test_m2_base_rejects_tool_choice(self):
        assert get_capabilities("MiniMax-M2").supports_tool_choice is False
