"""Pure CandleStore schema, normalization, key, and bar-validation helpers.

Contains no HTTP client: callers perform their own transport I/O and pass the
fetched bars into :func:`parse_and_validate_history_bars`.
"""

from __future__ import annotations

import math
from collections.abc import Callable
from dataclasses import dataclass
from datetime import UTC, date, datetime, time, timedelta
from typing import Any

from .market_clock import ET, KST

DAILY_TIMEFRAMES = frozenset({"D", "W", "M", "Y"})

_KR_INDEX_SYMBOL_MAP = {
    "001": "0001",
    "301": "1001",
    "101": "2001",
}
_KR_CORE_INDEX_SYMBOLS = frozenset({"0001", "1001", "2001"})
_US_SUPPORTED_INDEX_SYMBOLS = frozenset(
    {"SPI@SPX", "NAS@IXIC", "DJI@DJI", "USI@SOXX"}
)


class CandleStoreError(RuntimeError):
    """Base error for checked core history-cache reads."""


class CandleStoreDataError(CandleStoreError):
    """A cache response or request component is invalid."""


@dataclass(frozen=True)
class CandleStoreKey:
    asset: str
    market: str
    symbol: str
    timeframe: str = "D"


def safe_component(raw: str) -> str:
    """Return a validated path/key component or raise CandleStoreDataError."""
    value = raw.strip()
    if (
        not value
        or ".." in value
        or any(
            not (char.isascii() and (char.isalnum() or char in "-_@."))
            for char in value
        )
    ):
        raise CandleStoreDataError(
            f"unsafe candle-store component: {raw!r}"
        )
    return value


def normalize_timeframe(raw: str) -> str:
    """Normalize common interval aliases to the physical store timeframe."""
    value = raw.strip()
    lowered = value.lower()
    return {
        "d": "D",
        "1d": "D",
        "w": "W",
        "1w": "W",
        "m": "M",
        "1mo": "M",
        "y": "Y",
        "1y": "Y",
    }.get(lowered, lowered)


def coerce_date(value: str | date) -> date:
    """Coerce an ISO date string, date, or datetime to a date."""
    if isinstance(value, datetime):
        return value.date()
    if isinstance(value, date):
        return value
    return date.fromisoformat(value)


def as_of_cutoff(market: str, end_date: date) -> str:
    """Return the UTC ``as_of`` cutoff at the start of the next market day."""
    zone = ET if market == "us" else KST
    cutoff = datetime.combine(end_date + timedelta(days=1), time.min, zone)
    return min(datetime.now(UTC), cutoff).astimezone(UTC).isoformat()


def static_cache_key(
    key: CandleStoreKey,
    *,
    error: Callable[[str], Exception],
    us_axis: str | None = None,
) -> dict[str, Any]:
    """Build the core history-cache key dict for KRX/index/equity inputs.

    ``error`` maps a reason code to the caller's range-exception type.
    US equity callers resolve ``us_axis`` from listing metadata first.
    """
    symbol = key.symbol
    if key.market == "krx":
        axis = "J"
        if key.asset == "index_kr":
            symbol = _KR_INDEX_SYMBOL_MAP.get(symbol, symbol)
            if symbol not in _KR_CORE_INDEX_SYMBOLS:
                raise error("unsupported core index")
    elif key.asset == "index_us":
        if symbol not in _US_SUPPORTED_INDEX_SYMBOLS:
            raise error("unsupported core index")
        if key.timeframe == "Y":
            raise error("LS t3518 has no annual bars")
        axis = symbol.split("@", 1)[0]
    else:
        if us_axis is None:
            raise error("listing exchange unavailable")
        axis = us_axis
    return {
        "market": "us" if key.market == "us" else "kr",
        "axis": axis,
        "symbol": symbol,
        "timeframe": key.timeframe,
        "adjusted": key.asset.startswith("index_")
        or key.timeframe in DAILY_TIMEFRAMES,
        "session": "regular" if key.market == "us" else "J",
    }


def parse_and_validate_history_bars(
    bars: Any,
    *,
    key: CandleStoreKey,
    start_date: date,
    end_date: date,
) -> list[tuple[Any, ...]]:
    """Validate sorted/finite/integrity-checked bars and return in-range rows."""
    zone = ET if key.market == "us" else KST
    rows: list[tuple[Any, ...]] = []
    previous_ts: int | None = None
    try:
        for bar in bars:
            candle = bar["candle"]
            ts = candle["ts"]
            values = [
                float(candle[name])
                for name in ("open", "high", "low", "close", "volume")
            ]
            if (
                not isinstance(ts, int)
                or ts <= 0
                or previous_ts is not None
                and ts <= previous_ts
            ):
                raise ValueError("timestamp_not_strictly_increasing")
            if bar["state"] not in ("Closed", "Forming") or not all(
                math.isfinite(value) for value in values
            ):
                raise ValueError("invalid state/non-finite OHLCV")
            opened, high, low, close, volume = values
            if (
                min(opened, high, low, close) <= 0
                or volume < 0
                or low > min(opened, close)
                or max(opened, close) > high
            ):
                raise ValueError("OHLCV integrity violation")
            previous_ts = ts
            instant = datetime.fromtimestamp(ts, UTC)
            if key.timeframe not in DAILY_TIMEFRAMES:
                instant = instant.astimezone(zone)
            if start_date <= instant.date() <= end_date:
                rows.append((instant, *values))
    except (KeyError, TypeError, ValueError, OverflowError) as exc:
        raise CandleStoreDataError(
            "history-cache health=unverified: malformed bars"
        ) from exc
    return rows


__all__ = [
    "DAILY_TIMEFRAMES",
    "CandleStoreDataError",
    "CandleStoreError",
    "CandleStoreKey",
    "as_of_cutoff",
    "coerce_date",
    "normalize_timeframe",
    "parse_and_validate_history_bars",
    "safe_component",
    "static_cache_key",
]
