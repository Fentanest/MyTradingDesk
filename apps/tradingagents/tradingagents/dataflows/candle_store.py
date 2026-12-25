"""SPLIT-P3F: broker history via the core-owned POST /api/history-cache.

Public candle-store names remain for existing consumers. No file reads or
backfill requests; unhealthy/unverified history raises with the cache status.
"""

from __future__ import annotations

import os
from dataclasses import dataclass
from datetime import date
from pathlib import Path
from typing import Any

import pandas as pd
import requests
from mtd_shared.candle_store import (
    DAILY_TIMEFRAMES,
    CandleStoreDataError,
    CandleStoreError,
    CandleStoreKey,
    as_of_cutoff,
    normalize_timeframe,
    parse_and_validate_history_bars,
    safe_component,
    static_cache_key,
)
from mtd_shared.candle_store import (
    coerce_date as _coerce_date,
)
from mtd_shared.market_clock import ET, KST

_ = (DAILY_TIMEFRAMES, ET, KST)

_INDEX_SYMBOLS: dict[str, tuple[str, str, str]] = {
    "^KS11": ("index_kr", "krx", "001"),
    "KOSPI": ("index_kr", "krx", "001"),
    "^KQ11": ("index_kr", "krx", "301"),
    "KOSDAQ": ("index_kr", "krx", "301"),
    "KOSPI200": ("index_kr", "krx", "101"),
    "^GSPC": ("index_us", "us", "SPI@SPX"),
    "SPX": ("index_us", "us", "SPI@SPX"),
    "SPX500": ("index_us", "us", "SPI@SPX"),
    "US500": ("index_us", "us", "SPI@SPX"),
    "^IXIC": ("index_us", "us", "NAS@IXIC"),
    "COMP": ("index_us", "us", "NAS@IXIC"),
    "^DJI": ("index_us", "us", "DJI@DJI"),
    "^SOX": ("index_us", "us", "USI@SOXX"),
    "^SOXX": ("index_us", "us", "USI@SOXX"),
}
_UNSUPPORTED_EXCHANGE_SUFFIXES = (
    ".NS",
    ".BO",
    ".T",
    ".HK",
    ".L",
    ".TO",
    ".AX",
    ".SS",
    ".SZ",
)


class CandleStoreSymbolError(CandleStoreError):
    """The requested instrument has no canonical store mapping."""


@dataclass(frozen=True)
class CandleStoreRangeError(CandleStoreError):
    key: CandleStoreKey
    start_date: date
    end_date: date
    health: str = "unverified"
    reason: str | None = None

    def __str__(self) -> str:
        return (
            f"history-cache unavailable: health={self.health}; "
            f"{self.key.asset}:{self.key.market}:{self.key.symbol}:{self.key.timeframe} "
            f"({self.start_date}..{self.end_date}); reason={self.reason or 'not reported'}"
        )


_safe_component = safe_component


def map_candle_store_key(symbol: str, timeframe: str = "D") -> CandleStoreKey:
    """Map TA/Yahoo-style equity and index symbols to the E1 store key."""
    raw = symbol.strip().upper().rstrip("+")
    physical = _safe_component(normalize_timeframe(timeframe))
    if raw in _INDEX_SYMBOLS:
        asset, market, mapped = _INDEX_SYMBOLS[raw]
        return CandleStoreKey(asset, market, mapped, physical)

    if raw.endswith((".KS", ".KQ")):
        raw = raw[:-3]
    if raw.startswith("A") and len(raw) == 7 and raw[1:].isdigit():
        raw = raw[1:]
    if len(raw) == 6 and raw.isdigit():
        return CandleStoreKey("equity_kr", "krx", raw, physical)

    if raw.startswith("^") or raw.endswith(_UNSUPPORTED_EXCHANGE_SUFFIXES):
        raise CandleStoreSymbolError(
            f"no canonical candle-store mapping for index/exchange symbol {symbol!r}"
        )
    if any(char in raw for char in "=/"):
        raise CandleStoreSymbolError(
            f"no canonical candle-store mapping for non-equity symbol {symbol!r}"
        )
    return CandleStoreKey("equity_us", "us", _safe_component(raw), physical)


class CandleStoreProvider:
    """Read checked core history-cache responses as DataFrames."""

    def __init__(
        self,
        store_root: Path | None = None,
        core_engine_url: str | None = None,
        *,
        timeout_seconds: float = 5.0,
        session: Any | None = None,
    ) -> None:
        # Legacy constructor argument retained for caller compatibility; never read.
        self.core_engine_url = (
            core_engine_url or os.getenv("CORE_ENGINE_URL", "http://core-engine:2998")
        ).rstrip("/")
        self.timeout_seconds = timeout_seconds
        self.session = session or requests

    def read(
        self,
        symbol: str,
        start_date: str | date,
        end_date: str | date,
        *,
        timeframe: str = "D",
    ) -> pd.DataFrame:
        start = _coerce_date(start_date)
        end = _coerce_date(end_date)
        if start > end:
            raise CandleStoreDataError("candle-store start_date is after end_date")
        key = map_candle_store_key(symbol, timeframe)
        cache_key = self._cache_key(key, start, end)
        as_of = as_of_cutoff(key.market, end)
        try:
            response = self.session.post(
                f"{self.core_engine_url}/api/history-cache",
                json={"key": cache_key, "from": start.isoformat(),
                      "to": end.isoformat(), "as_of": as_of, "min_bars": 1},
                timeout=self.timeout_seconds,
            )
            response.raise_for_status()
            payload = response.json()
        except requests.RequestException as exc:
            raise CandleStoreRangeError(key, start, end, "query_failed", type(exc).__name__) from exc
        except (ValueError, TypeError) as exc:
            raise CandleStoreDataError("history-cache health=unverified: invalid JSON") from exc
        if not isinstance(payload, dict):
            raise CandleStoreDataError("history-cache health=unverified: expected object")
        health = payload.get("health", "unverified")
        if health != "healthy" or payload.get("verified") is not True:
            raise CandleStoreRangeError(key, start, end, str(health), payload.get("reason") or "not verified")
        if payload.get("key") != cache_key or not isinstance(payload.get("bars"), list):
            raise CandleStoreDataError("history-cache health=unverified: key/bars mismatch")
        rows = parse_and_validate_history_bars(
            payload["bars"],
            key=key,
            start_date=start,
            end_date=end,
        )
        if not rows:
            raise CandleStoreRangeError(key, start, end, "provider_not_provided", "no bars in requested range")
        frame = pd.DataFrame(rows, columns=["Date", "Open", "High", "Low", "Close", "Volume"])
        frame["Adj Close"] = frame["Close"]
        frame.attrs["history_cache"] = {
            name: payload.get(name) for name in ("health", "verified", "source", "as_of", "continuity")
        }
        return frame.set_index("Date", drop=False)

    def _cache_key(self, key: CandleStoreKey, start: date, end: date) -> dict[str, Any]:
        def _range_error(reason: str) -> CandleStoreRangeError:
            return CandleStoreRangeError(
                key, start, end, "provider_not_provided", reason
            )

        us_axis: str | None = None
        if key.market != "krx" and key.asset != "index_us":
            # Metadata only: never fetch history through the gateway or guess NAS.
            symbol = key.symbol
            base = (os.getenv("OPEN_TRADING_API_BASE_URL") or
                    os.getenv("OPEN_TRADING_API_DOCKER_BASE_URL") or "http://api-gateway:2997").rstrip("/")
            if base.endswith("/api"):
                base = base[:-4]
            try:
                response = self.session.get(
                    f"{base}/api/symbols/overseas/search",
                    params={"q": symbol, "limit": 20}, timeout=self.timeout_seconds,
                )
                response.raise_for_status()
                metadata = response.json()
                axes = {item["exchange"] for item in metadata["items"]
                        if item.get("symbol") == symbol and item.get("exchange") in {"NAS", "NYS", "AMS"}}
                if len(axes) != 1:
                    raise ValueError("unknown or ambiguous listing exchange")
                us_axis = axes.pop()
            except (requests.RequestException, KeyError, TypeError, ValueError, AttributeError) as exc:
                raise CandleStoreRangeError(key, start, end, "unverified", "listing exchange unavailable") from exc
        return static_cache_key(
            key,
            error=_range_error,
            us_axis=us_axis,
        )


def load_candle_store_ohlcv(
    symbol: str,
    start_date: str | date,
    end_date: str | date,
    *,
    timeframe: str = "D",
) -> pd.DataFrame:
    return CandleStoreProvider().read(
        symbol,
        start_date,
        end_date,
        timeframe=timeframe,
    )


__all__ = [
    "CandleStoreDataError",
    "CandleStoreError",
    "CandleStoreKey",
    "CandleStoreProvider",
    "CandleStoreRangeError",
    "CandleStoreSymbolError",
    "load_candle_store_ohlcv",
    "map_candle_store_key",
]
