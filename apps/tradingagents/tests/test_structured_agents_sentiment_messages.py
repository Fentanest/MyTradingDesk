"""Tests that the Sentiment Analyst also emits its report on the message bus."""

import pytest

from tradingagents.agents.analysts.sentiment_analyst import create_sentiment_analyst

from .structured_agents_sentiment_test_support import (
    make_sentiment_state,
    structured_sentiment_llm,
)


@pytest.mark.unit
class TestSentimentAnalystMessages:
    def test_sentiment_report_also_in_messages(self):
        captured = {}
        analyst = create_sentiment_analyst(structured_sentiment_llm(captured))
        result = analyst(make_sentiment_state())
        assert len(result["messages"]) == 1
        assert result["sentiment_report"] == result["messages"][0].content
