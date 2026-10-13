"""Tests that every SentimentBand tier renders."""

import pytest

from tradingagents.agents.schemas import (
    SentimentBand,
    SentimentReport,
    render_sentiment_report,
)


@pytest.mark.unit
class TestRenderSentimentReportBands:
    def test_all_six_bands_render(self):
        for band in SentimentBand:
            report = SentimentReport(
                overall_band=band,
                overall_score=5.0,
                confidence="medium",
                narrative="n",
            )
            assert band.value in render_sentiment_report(report)
