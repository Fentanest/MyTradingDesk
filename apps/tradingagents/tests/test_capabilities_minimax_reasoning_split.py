"""MiniMax capability-table regressions for reasoning-split flags."""

import pytest

from tradingagents.llm_clients.capabilities import get_capabilities


@pytest.mark.unit
class TestMinimaxReasoningSplit:
    def test_m2_x_requires_reasoning_split(self):
        for model in ("MiniMax-M2.7", "MiniMax-M2.5-highspeed", "MiniMax-M2"):
            assert get_capabilities(model).requires_reasoning_split is True

    def test_future_m3_inherits_reasoning_split(self):
        assert get_capabilities("MiniMax-M3-highspeed").requires_reasoning_split is True

    def test_non_reasoning_minimax_does_not_get_reasoning_split(self):
        for model in ("minimax-text-01", "MiniMax-Coding-Plan", "abab6.5-chat"):
            assert get_capabilities(model).requires_reasoning_split is False
