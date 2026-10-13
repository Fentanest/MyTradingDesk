"""Tests that an out-of-range SentimentReport score is rejected."""

import pytest
from pydantic import ValidationError

from tradingagents.agents.schemas import SentimentBand, SentimentReport


@pytest.mark.unit
class TestRenderSentimentReportScoreRange:
    def test_score_out_of_range_rejected(self):
        with pytest.raises(ValidationError):
            SentimentReport(
                overall_band=SentimentBand.BULLISH,
                overall_score=11.0,
                confidence="high",
                narrative="n",
            )
