"""Tests for SignalProcessor as a thin adapter over the rating heuristic."""

from unittest.mock import MagicMock

import pytest

from tradingagents.graph.signal_processing import SignalProcessor


@pytest.mark.unit
class TestSignalProcessor:
    def test_returns_rating_from_pm_markdown(self):
        sp = SignalProcessor()
        md = "**Rating**: Overweight\n\n**Executive Summary**: Build gradually."
        assert sp.process_signal(md) == "Overweight"

    def test_makes_no_llm_calls(self):
        llm = MagicMock()
        sp = SignalProcessor(llm)
        sp.process_signal("Rating: Buy\nDetails.")
        llm.invoke.assert_not_called()
        llm.with_structured_output.assert_not_called()

    def test_unparseable_rating_requires_review(self):
        sp = SignalProcessor()
        assert sp.process_signal("Plain prose without a recommendation.") == "REVIEW"
