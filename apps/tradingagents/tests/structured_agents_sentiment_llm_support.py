"""LLM doubles for Sentiment Analyst structured-output regression tests."""

from __future__ import annotations

from tradingagents.agents.schemas import SentimentBand, SentimentReport

from .structured_llm_test_support import structured_llm


def structured_sentiment_llm(captured: dict, report: SentimentReport | None = None):
    """MagicMock LLM whose structured binding captures the prompt and returns a
    real SentimentReport so ``render_sentiment_report`` works."""
    if report is None:
        report = SentimentReport(
            overall_band=SentimentBand.BULLISH,
            overall_score=7.5,
            confidence="high",
            narrative="StockTwits 75% bullish. News constructive. Reddit upbeat.",
        )
    return structured_llm(captured, report)
