"""Deterministic yfinance stand-ins for advanced_market_data tests.

Frames mirror the schema yfinance 1.5.2 actually returns (verified against a
live ``yf.Ticker("AAPL")`` inside the tradingagents-web container), so the
formatters are exercised against the real column names rather than the legacy
ones the module used to assume.
"""

from __future__ import annotations

from contextlib import contextmanager
from typing import Any, Iterable
from unittest import mock

import pandas as pd

from tradingagents.dataflows import advanced_market_data as amd


def upgrades_downgrades_frame() -> pd.DataFrame:
    """``Ticker.upgrades_downgrades``: DatetimeIndex named ``GradeDate``."""
    return pd.DataFrame(
        {
            "Firm": ["Morgan Stanley", "HSBC", "Keybanc"],
            "ToGrade": ["Overweight", "Buy", "Underweight"],
            "FromGrade": ["Equal-Weight", "Hold", "Sector Weight"],
            "Action": ["up", "up", "down"],
            "priceTargetAction": ["Raises", "Raises", "Initiates"],
            "currentPriceTarget": [400.0, 300.0, 250.0],
            # 0.0 is how yfinance reports "no prior target" (new coverage).
            "priorPriceTarget": [360.0, 260.0, 0.0],
        },
        index=pd.DatetimeIndex(
            ["2026-07-23 17:45:07", "2026-07-17 17:00:52", "2026-07-14 11:03:11"],
            name="GradeDate",
        ),
    )


def recommendation_trend_frame() -> pd.DataFrame:
    """``Ticker.recommendations``: the recommendationTrend aggregate.

    Modern yfinance returns period/strongBuy/buy/hold/sell/strongSell over a
    RangeIndex — there is no Firm / To Grade / Action column anywhere.
    """
    return pd.DataFrame(
        {
            "period": ["0m", "-1m", "-2m"],
            "strongBuy": [6, 6, 7],
            "buy": [23, 22, 23],
            "hold": [14, 16, 15],
            "sell": [2, 1, 1],
            "strongSell": [2, 2, 2],
        }
    )


def legacy_recommendations_frame() -> pd.DataFrame:
    """The pre-0.2 yfinance per-firm grade log, kept as a fallback shape."""
    return pd.DataFrame(
        {
            "Firm": ["Barclays"],
            "To Grade": ["Overweight"],
            "From Grade": ["Equal Weight"],
            "Action": ["up"],
        },
        index=pd.DatetimeIndex(["2026-07-20 12:00:00"], name="Date"),
    )


def holders_frame() -> pd.DataFrame:
    return pd.DataFrame(
        {
            "Holder": ["Vanguard Group Inc"],
            "Shares": [1_300_000_000],
            "Value": [300_000_000_000],
            "pctHeld": [0.0851],
        }
    )


def option_chain_frame(strike: float) -> pd.DataFrame:
    return pd.DataFrame(
        {
            "strike": [strike],
            "openInterest": [1000],
            "volume": [10],
            "impliedVolatility": [0.25],
        }
    )


class _FakeChain:
    def __init__(self, calls: pd.DataFrame, puts: pd.DataFrame):
        self.calls = calls
        self.puts = puts


class FakeTicker:
    """Records the symbol it was constructed with and every chain request."""

    instances: list["FakeTicker"] = []

    def __init__(
        self,
        symbol: str,
        *,
        upgrades: Any = None,
        recommendations: Any = None,
        institutional: Any = None,
        mutualfund: Any = None,
        expiries: Iterable[str] = (),
        info: dict | None = None,
    ):
        self.symbol = symbol
        self.upgrades_downgrades = upgrades
        self.recommendations = recommendations
        self.institutional_holders = institutional
        self.mutualfund_holders = mutualfund
        self.options = tuple(expiries)
        self.info = info or {}
        self.chain_requests: list[str] = []

    def option_chain(self, expiry: str) -> _FakeChain:
        self.chain_requests.append(expiry)
        # Distinct strikes per expiry so a mis-bound closure shows up in output.
        strike = 100.0 + self.options.index(expiry)
        return _FakeChain(option_chain_frame(strike), option_chain_frame(strike))


@contextmanager
def patched_ticker(**kwargs):
    """Patch ``yf.Ticker`` in advanced_market_data with a recording fake.

    Yields the list of constructed fakes so a test can assert both the symbol
    the module resolved and the calls it made.
    """
    built: list[FakeTicker] = []

    def _factory(symbol: str) -> FakeTicker:
        ticker = FakeTicker(symbol, **kwargs)
        built.append(ticker)
        return ticker

    with mock.patch.object(amd.yf, "Ticker", _factory):
        yield built
