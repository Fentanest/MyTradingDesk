"""Fed Funds(ZQ) 12개월 기간구조. Fed 예측시장과 별도 신호로 제공한다.

yfinance가 의도적으로 남는 두 모듈 중 하나다. ZQ CME 선물은 LS 해외
주식/ETP 캔들스토어의 유니버스가 아니므로 이 어댑터의 배치 조회를 유지한다.
"""

from __future__ import annotations

from datetime import UTC, date, datetime
from typing import Any
from zoneinfo import ZoneInfo

import pandas as pd
import yfinance as yf

from service.config import get_settings
from ..common import SourceBlockResult
from ._clock import KST
from .source_cache import source_response_cache


_MONTH_CODES = "FGHJKMNQUVXZ"
_ET = ZoneInfo("America/New_York")


def build_zq_symbols(start: date) -> list[str]:
    symbols: list[str] = []
    year = start.year
    month = start.month
    for offset in range(12):
        resolved_month = ((month - 1 + offset) % 12) + 1
        resolved_year = year + ((month - 1 + offset) // 12)
        symbols.append(f"ZQ{_MONTH_CODES[resolved_month - 1]}{resolved_year % 100:02d}.CBT")
    return symbols


def _contract_month(symbol: str) -> str | None:
    try:
        code = symbol[2]
        month = _MONTH_CODES.index(code) + 1
        year = 2000 + int(symbol[3:5])
    except (ValueError, IndexError):
        return None
    return f"{year:04d}-{month:02d}"


def _current(value: datetime | None) -> datetime:
    now = value or datetime.now(UTC)
    return now.replace(tzinfo=UTC) if now.tzinfo is None else now


def _guard(market: str, analysis_date: str, now: datetime) -> str | None:
    zone = KST if market.lower() == "kr" else _ET
    today = now.astimezone(zone).date().isoformat()
    if analysis_date < today:
        return "historical_unavailable"
    if analysis_date > today:
        return "future_unavailable"
    return None


def _download(symbols: list[str]) -> pd.DataFrame:
    key = ("zq_curve", tuple(symbols), "1mo", "1d")
    return source_response_cache.get_or_load(
        key,
        lambda: yf.download(
            symbols,
            period="1mo",
            interval="1d",
            auto_adjust=False,
            progress=False,
            threads=4,
            timeout=10,
        ),
        ttl_seconds=get_settings().bundle_ttl_seconds,
    )


def _close_series(frame: pd.DataFrame, symbol: str) -> pd.Series:
    if frame.empty:
        return pd.Series(dtype=float)
    columns = frame.columns
    try:
        if isinstance(columns, pd.MultiIndex):
            if ("Close", symbol) in columns:
                series = frame[("Close", symbol)]
            elif (symbol, "Close") in columns:
                series = frame[(symbol, "Close")]
            else:
                return pd.Series(dtype=float)
        elif "Close" in columns and len(columns) == 1:
            series = frame["Close"]
        else:
            return pd.Series(dtype=float)
    except (KeyError, TypeError):
        return pd.Series(dtype=float)
    return pd.to_numeric(series, errors="coerce").dropna()


def _date_index(series: pd.Series) -> list[date]:
    dates: list[date] = []
    for value in series.index:
        try:
            dates.append(pd.Timestamp(value).date())
        except (TypeError, ValueError):
            continue
    return sorted(set(dates))


def _freshness(quote_date: date, reference_dates: list[date]) -> tuple[str, int | None]:
    if len(reference_dates) < 4:
        return "unknown", None
    if quote_date < reference_dates[0]:
        return "stale", len(reference_dates)
    sessions_behind = sum(1 for value in reference_dates if value > quote_date)
    return ("stale" if sessions_behind > 3 else "fresh"), sessions_behind


def rates_futures_error_result(exc: Exception) -> SourceBlockResult:
    return SourceBlockResult(
        block=f"## Fed Funds 선물 기간구조\n- 상태: unavailable ({exc})",
        status="unavailable",
        metadata={"quote_source": "yfinance", "reason": str(exc), "contracts": []},
    )


def fetch_fed_funds_curve(
    market: str,
    analysis_date: str,
    *,
    now: datetime | None = None,
) -> SourceBlockResult:
    current = _current(now)
    guard = _guard(market, analysis_date, current)
    if guard:
        return SourceBlockResult(
            block=f"## Fed Funds 선물 기간구조\n- 상태: {guard} (현재 곡선을 소급 또는 선행 게재하지 않음)",
            status=guard,  # type: ignore[arg-type]
            metadata={"analysis_date": analysis_date, "quote_source": "yfinance", "contracts": []},
        )

    start_month = current.astimezone(_ET).date().replace(day=1)
    symbols = build_zq_symbols(start_month)
    try:
        frame = _download(symbols)
    except Exception as exc:
        return rates_futures_error_result(exc)

    reference_dates = _date_index(_close_series(frame, symbols[0]))
    contracts: list[dict[str, Any]] = []
    missing = 0
    for symbol in symbols:
        series = _close_series(frame, symbol)
        if series.empty:
            missing += 1
            contracts.append({"symbol": symbol, "contract_month": _contract_month(symbol), "quote_date": None, "close": None, "implied_rate": None, "freshness": "unknown", "sessions_behind": None})
            continue
        quote_date = pd.Timestamp(series.index[-1]).date()
        close = float(series.iloc[-1])
        freshness, sessions_behind = _freshness(quote_date, reference_dates)
        contracts.append(
            {
                "symbol": symbol,
                "contract_month": _contract_month(symbol),
                "quote_date": quote_date.isoformat(),
                "close": close,
                "implied_rate": 100.0 - close,
                "freshness": freshness,
                "sessions_behind": sessions_behind,
            }
        )

    usable = [contract for contract in contracts if contract["close"] is not None]
    if not usable:
        return SourceBlockResult(
            block="## Fed Funds 선물 기간구조\n- 상태: unavailable (12개 월물 모두 가격 없음)",
            status="unavailable",
            metadata={"analysis_date": analysis_date, "quote_source": "yfinance", "contracts": contracts},
        )
    status = "incomplete" if missing else "ok"
    fetched_at = current.astimezone(UTC).replace(microsecond=0).isoformat().replace("+00:00", "Z")
    lines = [
        "## Fed Funds 선물 기간구조",
        f"- 상태: {status} · 출처: yfinance · 기준일: {analysis_date}",
        "- 주의: 월물의 100-종가를 단순 내재금리로 표시합니다. FOMC 회차확률로 변환한 CME FedWatch와 직접 비교가 아닙니다.",
    ]
    for contract in contracts:
        if contract["close"] is None:
            lines.append(f"- {contract['symbol']}: 가격 없음 (보간하지 않음)")
            continue
        lines.append(
            f"- {contract['symbol']}: 종가 {contract['close']:.4f} · 단순 내재금리 {contract['implied_rate']:.4f}% "
            f"· quote_date {contract['quote_date']} · {contract['freshness']}"
        )
    return SourceBlockResult(
        block="\n".join(lines),
        status=status,  # type: ignore[arg-type]
        fetched_at=fetched_at,
        metadata={"analysis_date": analysis_date, "quote_source": "yfinance", "contracts": contracts},
    )
