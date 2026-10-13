"""Tests for the Sentiment Analyst free-text fallback paths."""

from unittest.mock import MagicMock

import pytest

from tradingagents.agents.analysts.sentiment_analyst import create_sentiment_analyst

from .structured_agents_sentiment_test_support import make_sentiment_state


@pytest.mark.unit
class TestSentimentAnalystFallback:
    def test_falls_back_to_freetext_when_structured_unavailable(self):
        plain = (
            "**Overall Sentiment:** **Bearish** (Score: 3.0/10)\n"
            "**Confidence:** Low\n\nLimited data."
        )
        llm = MagicMock()
        llm.with_structured_output.side_effect = NotImplementedError("provider unsupported")
        llm.invoke.return_value = MagicMock(content=plain)
        result = create_sentiment_analyst(llm)(make_sentiment_state())
        assert result["sentiment_report"] == plain

    def test_falls_back_to_freetext_when_structured_call_fails(self):
        plain = "Fallback free-text sentiment."
        structured = MagicMock()
        structured.invoke.side_effect = ValueError("bad JSON from model")
        llm = MagicMock()
        llm.with_structured_output.return_value = structured
        llm.invoke.return_value = MagicMock(content=plain)
        result = create_sentiment_analyst(llm)(make_sentiment_state())
        assert result["sentiment_report"] == plain
