"""Portfolio-manager initial-state past_context passthrough regression."""

from tradingagents.graph.propagation import Propagator


class TestPortfolioManagerContextPassthrough:
    def test_past_context_in_initial_state(self):
        propagator = Propagator()
        state = propagator.create_initial_state("NVDA", "2026-01-10", past_context="some context")
        assert "past_context" in state
        assert state["past_context"] == "some context"
