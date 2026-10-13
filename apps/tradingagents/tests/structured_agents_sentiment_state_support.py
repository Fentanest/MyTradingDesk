"""State fixtures for Sentiment Analyst structured-output regression tests."""

from __future__ import annotations


def make_sentiment_state():
    return {
        "company_of_interest": "NVDA",
        "trade_date": "2026-01-15",
        "asset_type": "stock",
        "messages": [],
    }
