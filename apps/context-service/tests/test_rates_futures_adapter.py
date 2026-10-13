from __future__ import annotations

from datetime import UTC, date, datetime

import pandas as pd
import pytest

from service.providers.adapters import rates_futures as rates
from service.providers.adapters.source_cache import source_response_cache


@pytest.fixture(autouse=True)
def _clear_cache():
    source_response_cache.clear()
    yield
    source_response_cache.clear()


def test_zq_symbols_cross_year_boundary():
    symbols = rates.build_zq_symbols(date(2026, 12, 1))
    assert symbols[0] == "ZQZ26.CBT"
    assert symbols[1] == "ZQF27.CBT"
    assert len(symbols) == 12
    assert rates._contract_month(symbols[0]) == "2026-12"
    assert rates._contract_month(symbols[1]) == "2027-01"


def test_curve_batches_once_and_does_not_interpolate_missing_contract(monkeypatch):
    source_response_cache.clear()
    symbols = rates.build_zq_symbols(date(2026, 8, 1))
    dates = pd.to_datetime(["2026-08-14", "2026-08-17", "2026-08-18", "2026-08-19", "2026-08-20"])
    columns = pd.MultiIndex.from_product([["Close"], symbols])
    frame = pd.DataFrame(95.0, index=dates, columns=columns)
    frame.loc[:, ("Close", symbols[1])] = float("nan")
    calls = []

    def fake_download(requested, **kwargs):
        calls.append((requested, kwargs))
        return frame

    monkeypatch.setattr(rates.yf, "download", fake_download)
    result = rates.fetch_fed_funds_curve(
        "us", "2026-08-20", now=datetime(2026, 8, 20, 18, tzinfo=UTC)
    )
    assert result.status == "incomplete"
    assert len(calls) == 1
    assert calls[0][0] == symbols
    assert calls[0][1] == {
        "period": "1mo",
        "interval": "1d",
        "auto_adjust": False,
        "progress": False,
        "threads": 4,
        "timeout": 10,
    }
    assert result.metadata["quote_source"] == "yfinance"
    assert "price_source" not in result.metadata
    assert result.metadata["contracts"][1]["close"] is None


def test_freshness_counts_reference_sessions_not_weekdays():
    reference = [date(2026, 8, day) for day in (14, 17, 18, 19, 20)]
    assert rates._freshness(date(2026, 8, 18), reference) == ("fresh", 2)
    assert rates._freshness(date(2026, 8, 17), reference) == ("fresh", 3)
    assert rates._freshness(date(2026, 8, 14), reference) == ("stale", 4)
    assert rates._freshness(date(2026, 8, 18), reference[:3]) == ("unknown", None)
    assert rates._freshness(date(2026, 8, 1), reference) == ("stale", 5)


@pytest.mark.parametrize(
    "market, analysis_date, expected",
    [
        ("us", "2026-08-18", "historical_unavailable"),
        ("us", "2026-08-20", "future_unavailable"),
        ("kr", "2026-08-20", "ok"),
    ],
)
def test_zq_date_guard_uses_market_zone_before_download(monkeypatch, market, analysis_date, expected):
    calls = []
    now = datetime(2026, 8, 20, 1, tzinfo=UTC)  # ET 08-19, KST 08-20
    if expected == "ok":
        symbols = rates.build_zq_symbols(date(2026, 8, 1))
        frame = pd.DataFrame(
            95.0,
            index=pd.to_datetime(["2026-08-17", "2026-08-18", "2026-08-19", "2026-08-20"]),
            columns=pd.MultiIndex.from_product([["Close"], symbols]),
        )
        monkeypatch.setattr(rates.yf, "download", lambda *args, **kwargs: (calls.append(args[0]) or frame))
    else:
        monkeypatch.setattr(rates.yf, "download", lambda *args, **kwargs: pytest.fail("guarded date reached download"))

    result = rates.fetch_fed_funds_curve(market, analysis_date, now=now)

    assert result.status == expected
    assert result.metadata["analysis_date"] == analysis_date
    assert (len(calls) == 1) is (expected == "ok")


def test_zq_all_missing_is_unavailable_without_interpolation(monkeypatch):
    source_response_cache.clear()
    monkeypatch.setattr(rates.yf, "download", lambda *args, **kwargs: pd.DataFrame())

    result = rates.fetch_fed_funds_curve(
        "us", "2026-08-20", now=datetime(2026, 8, 20, 18, tzinfo=UTC)
    )

    assert result.status == "unavailable"
    assert len(result.metadata["contracts"]) == 12
    assert all(contract["close"] is None for contract in result.metadata["contracts"])
