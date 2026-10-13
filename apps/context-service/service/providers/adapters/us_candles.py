"""US daily history from the core cache, using its checked pandas boundary."""

from __future__ import annotations

from datetime import datetime, timedelta
from zoneinfo import ZoneInfo

import pandas as pd

from .candle_store import ContextCandleStore

_PERIOD_DAYS = {"1mo": 45, "3mo": 120, "6mo": 240, "1y": 550, "2y": 900, "5y": 2200}


def fetch_us_daily_candles(
    ticker: str,
    *,
    period: str = "6mo",
    curr_date: str | None = None,
    timeout_seconds: float = 15.0,
) -> pd.DataFrame:
    end = (datetime.strptime(curr_date, "%Y-%m-%d").date() if curr_date
           else datetime.now(ZoneInfo("America/New_York")).date())
    start = end - timedelta(days=_PERIOD_DAYS.get(period, _PERIOD_DAYS["6mo"]))
    frame = ContextCandleStore(timeout_seconds=timeout_seconds).read_daily(ticker, start, end)
    # Preserve the prior US adapter's date-only, timezone-naive pandas boundary.
    frame.index = frame.index.tz_localize(None)
    return frame.drop(columns=["Date"])
