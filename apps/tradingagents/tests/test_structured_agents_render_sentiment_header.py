"""Tests for the SentimentReport render header (band, score, confidence)."""

import pytest

from tradingagents.agents.schemas import (
    SentimentBand,
    SentimentReport,
    render_sentiment_report,
)


@pytest.mark.unit
class TestRenderSentimentReportHeader:
    def test_header_contains_band_and_score(self):
        report = SentimentReport(
            overall_band=SentimentBand.BULLISH,
            overall_score=7.2,
            confidence="high",
            narrative="Source breakdown here.",
        )
        markdown = render_sentiment_report(report)
        assert "**Overall Sentiment:** **Bullish**" in markdown
        assert "(Score: 7.2/10)" in markdown

    def test_header_contains_confidence(self):
        report = SentimentReport(
            overall_band=SentimentBand.NEUTRAL,
            overall_score=5.0,
            confidence="low",
            narrative="Limited data.",
        )
        assert "**Confidence:** Low" in render_sentiment_report(report)
