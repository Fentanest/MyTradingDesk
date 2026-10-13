"""Tests that the SentimentReport narrative survives rendering verbatim."""

import pytest

from tradingagents.agents.schemas import (
    SentimentBand,
    SentimentReport,
    render_sentiment_report,
)


@pytest.mark.unit
class TestRenderSentimentReportNarrative:
    def test_narrative_preserved_in_output(self):
        narrative = (
            "## Breakdown\n\nStockTwits: 70% bullish.\n\n"
            "| Signal | Direction |\n|---|---|\n| News | Neutral |"
        )
        report = SentimentReport(
            overall_band=SentimentBand.MILDLY_BULLISH,
            overall_score=6.0,
            confidence="medium",
            narrative=narrative,
        )
        assert narrative in render_sentiment_report(report)
