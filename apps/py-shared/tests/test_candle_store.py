from __future__ import annotations

from datetime import UTC, date, datetime

import pytest

from mtd_shared.candle_store import (
    DAILY_TIMEFRAMES,
    CandleStoreDataError,
    CandleStoreError,
    CandleStoreKey,
    as_of_cutoff,
    coerce_date,
    normalize_timeframe,
    parse_and_validate_history_bars,
    safe_component,
    static_cache_key,
)


def _bar(ts: int, **overrides) -> dict:
    candle = {
        "ts": ts,
        "open": 100,
        "high": 102,
        "low": 99,
        "close": 101,
        "volume": 10,
    }
    candle.update(overrides)
    return {"state": "Closed", "candle": candle}


def test_components_and_timeframes() -> None:
    assert "D" in DAILY_TIMEFRAMES
    assert normalize_timeframe(" 1D ") == "D"
    assert normalize_timeframe("1mo") == "M"
    assert normalize_timeframe("60m") == "60m"
    assert safe_component("SPI@SPX") == "SPI@SPX"
    with pytest.raises(CandleStoreDataError):
        safe_component("../x")


def test_coerce_date_accepts_strings_dates_and_datetimes() -> None:
    assert coerce_date("2026-08-28") == date(2026, 8, 28)
    assert coerce_date(date(2026, 8, 28)) == date(2026, 8, 28)
    assert coerce_date(datetime(2026, 8, 28, 9, 30)) == date(2026, 8, 28)


def test_as_of_cutoff_is_utc_and_market_scoped() -> None:
    end = date(2020, 1, 2)
    assert as_of_cutoff("us", end) == "2020-01-03T05:00:00+00:00"
    assert as_of_cutoff("kr", end) == "2020-01-02T15:00:00+00:00"


def test_static_cache_key_krx_index_and_index_us() -> None:
    def error(reason: str) -> Exception:
        return RuntimeError(reason)

    key = CandleStoreKey("index_kr", "krx", "001")
    assert static_cache_key(key, error=error) == {
        "market": "kr",
        "axis": "J",
        "symbol": "0001",
        "timeframe": "D",
        "adjusted": True,
        "session": "J",
    }
    us_key = CandleStoreKey("index_us", "us", "SPI@SPX")
    assert static_cache_key(us_key, error=error)["axis"] == "SPI"
    with pytest.raises(RuntimeError, match="no annual bars"):
        static_cache_key(
            CandleStoreKey("index_us", "us", "SPI@SPX", "Y"),
            error=error,
        )
    with pytest.raises(RuntimeError, match="unsupported core index"):
        static_cache_key(CandleStoreKey("index_kr", "krx", "999"), error=error)
    equity = CandleStoreKey("equity_us", "us", "IBM", "1m")
    assert static_cache_key(equity, error=error, us_axis="NYS") == {
        "market": "us",
        "axis": "NYS",
        "symbol": "IBM",
        "timeframe": "1m",
        "adjusted": False,
        "session": "regular",
    }


def test_parse_and_validate_history_bars_filters_range_and_validates() -> None:
    start = date(2026, 8, 28)
    end = start
    key = CandleStoreKey("equity_kr", "krx", "005930")
    in_range = int(datetime(2026, 8, 28, 0, 0, tzinfo=UTC).timestamp())
    out_range = int(datetime(2026, 8, 27, 0, 0, tzinfo=UTC).timestamp())
    rows = parse_and_validate_history_bars(
        [_bar(out_range), _bar(in_range)],
        key=key,
        start_date=start,
        end_date=end,
    )
    assert len(rows) == 1
    assert rows[0][0] == datetime(2026, 8, 28, 0, 0, tzinfo=UTC)
    assert rows[0][1:] == (100.0, 102.0, 99.0, 101.0, 10.0)


@pytest.mark.parametrize(
    "bars",
    [
        [_bar(0)],
        [_bar(10), _bar(10)],
        [{"state": "Unknown", "candle": {"ts": 10, "open": 1, "high": 2, "low": 1, "close": 2, "volume": 1}}],
        [_bar(10, low=103)],
        [_bar(10, volume=-1)],
        [{"state": "Closed"}],
    ],
)
def test_parse_and_validate_history_bars_rejects_malformed(bars) -> None:
    key = CandleStoreKey("equity_kr", "krx", "005930")
    day = date(2026, 8, 28)
    with pytest.raises(CandleStoreDataError, match="malformed bars"):
        parse_and_validate_history_bars(
            bars, key=key, start_date=day, end_date=day
        )


def test_error_hierarchy() -> None:
    assert issubclass(CandleStoreDataError, CandleStoreError)
