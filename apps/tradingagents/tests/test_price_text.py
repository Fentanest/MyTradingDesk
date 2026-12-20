"""Prices keep their significant digits (#1567)."""

from __future__ import annotations

import pandas as pd
import pytest

from tradingagents.dataflows.stockstats_utils import price_text


@pytest.mark.unit
@pytest.mark.parametrize("value, text", [
    (0.00000503123456, "0.00000503123"),
    (1.123456, "1.12346"),
    (763.960022, "763.96"),
    (81074.1875, "81074.19"),
    (100.0, "100.00"),
    (-0.0012345678, "-0.00123457"),
    (0.0, "0.00"),
])
def test_price_text(value, text):
    assert price_text(value) == text


@pytest.mark.unit
def test_the_snapshot_shows_a_sub_cent_close(monkeypatch):
    import tradingagents.dataflows.market_data_validator as validator

    dates = pd.bdate_range("2026-05-11", "2026-05-15")
    data = pd.DataFrame({
        "Date": dates,
        "Open": [0.00000501] * len(dates),
        "High": [0.00000512] * len(dates),
        "Low": [0.00000499] * len(dates),
        "Close": [0.00000503] * len(dates),
        "Volume": [10**9] * len(dates),
    })
    monkeypatch.setattr(validator, "load_ohlcv", lambda s, d, fill_gaps=True: data)
    text = validator.build_verified_market_snapshot("SHIB-USD", "2026-05-15")
    assert "| Close | 0.00000503 |" in text and "| Close | 0.00 |" not in text
