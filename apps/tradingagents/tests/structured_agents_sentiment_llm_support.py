"""LLM doubles for Sentiment Analyst structured-output regression tests."""

from __future__ import annotations

from unittest.mock import MagicMock

from tradingagents.agents.schemas import SentimentBand, SentimentReport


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
    structured = MagicMock()
    structured.invoke.side_effect = lambda prompt: (
        captured.__setitem__("prompt", prompt) or report
    )
    llm = MagicMock()
    llm.with_structured_output.return_value = structured
    return llm
