"""Return-history fixture support for TradingMemoryLog regression slices."""

from __future__ import annotations

import pandas as pd


def _price_df(prices):
    """Minimal DataFrame matching the candle-store provider output shape."""
    return pd.DataFrame(
        {"Close": prices},
        index=pd.date_range("2026-01-05", periods=len(prices), freq="B"),
    )
