"""Tests for structured Sentiment Analyst markdown output."""

import pytest

from tradingagents.agents.analysts.sentiment_analyst import create_sentiment_analyst
from tradingagents.agents.schemas import SentimentBand, SentimentReport

from .structured_agents_sentiment_test_support import (
    make_sentiment_state,
    structured_sentiment_llm,
)


@pytest.mark.unit
class TestSentimentAnalystStructuredMarkdown:
    def test_structured_path_produces_rendered_markdown(self):
        captured = {}
        report = SentimentReport(
            overall_band=SentimentBand.MILDLY_BEARISH,
            overall_score=4.0,
            confidence="medium",
            narrative="Mixed signals across sources.",
        )
        analyst = create_sentiment_analyst(structured_sentiment_llm(captured, report))
        sentiment_report = analyst(make_sentiment_state())["sentiment_report"]
        assert "**Overall Sentiment:** **Mildly Bearish**" in sentiment_report
        assert "(Score: 4.0/10)" in sentiment_report
        assert "Mixed signals across sources." in sentiment_report
