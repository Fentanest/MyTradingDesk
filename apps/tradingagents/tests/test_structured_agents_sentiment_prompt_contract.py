"""Tests for the Sentiment Analyst structured prompt contract."""

import pytest

from tradingagents.agents.analysts.sentiment_analyst import create_sentiment_analyst

from .structured_agents_sentiment_test_support import (
    make_sentiment_state,
    structured_sentiment_llm,
)


@pytest.mark.unit
class TestSentimentAnalystPromptContract:
    def test_prompt_contains_ticker(self):
        captured = {}
        create_sentiment_analyst(structured_sentiment_llm(captured))(
            make_sentiment_state()
        )
        assert any("NVDA" in str(message) for message in captured["prompt"])
