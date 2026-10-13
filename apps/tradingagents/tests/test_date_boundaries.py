"""Candle-store price readers preserve inclusive requested date boundaries."""

from __future__ import annotations

import pandas as pd
import pytest

import tradingagents.dataflows.stockstats_utils as su
import tradingagents.dataflows.y_finance as price_data


def _frame(start: str, end: str) -> pd.DataFrame:
    dates = pd.to_datetime([start, end], utc=True)
    frame = pd.DataFrame(
        {
            "Date": dates,
            "Open": [1.0, 2.0],
            "High": [1.0, 2.0],
            "Low": [1.0, 2.0],
            "Close": [1.0, 2.0],
            "Volume": [1.0, 2.0],
            "Adj Close": [1.0, 2.0],
        }
    )
    return frame.set_index("Date", drop=False)


@pytest.mark.unit
def test_stock_data_passes_inclusive_dates_to_candle_store(monkeypatch):
    captured = {}

    def read(symbol, start, end):
        captured.update(symbol=symbol, start=start, end=end)
        return _frame(start, end)

    monkeypatch.setattr(price_data, "load_candle_store_ohlcv", read)
    out = price_data.get_candle_store_data("AAPL", "2025-05-01", "2025-05-09")

    assert captured == {"symbol": "AAPL", "start": "2025-05-01", "end": "2025-05-09"}
    assert "to 2025-05-09" in out
    assert "# Source: core history-cache" in out


@pytest.mark.unit
def test_indicator_window_requests_exact_five_year_cutoff(monkeypatch):
    captured = {}

    def read(symbol, start, end):
        captured.update(symbol=symbol, start=start, end=end)
        return _frame(start, end)

    monkeypatch.setattr(su, "load_candle_store_ohlcv", read)
    su.load_ohlcv("AAPL", "2026-08-31")

    assert captured == {
        "symbol": "AAPL",
        "start": "2021-08-31",
        "end": "2026-08-31",
    }
