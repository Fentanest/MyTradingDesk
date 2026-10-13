"""Portfolio-manager initial-state past_context default regression."""

from tradingagents.graph.propagation import Propagator


class TestPortfolioManagerContextDefault:
    def test_past_context_defaults_to_empty(self):
        propagator = Propagator()
        state = propagator.create_initial_state("NVDA", "2026-01-10")
        assert state["past_context"] == ""
