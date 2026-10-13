from __future__ import annotations


def build_fake_history_overview(ticker: str) -> dict:
    return {
        "requested_ticker": ticker,
        "normalized_ticker": ticker,
        "company_query": ticker,
    }
