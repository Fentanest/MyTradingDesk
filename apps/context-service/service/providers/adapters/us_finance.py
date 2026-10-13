from __future__ import annotations

from ..indicators import (
    build_technical_indicators_block,
    compute_technical_indicators,
)
from .candle_store import CandleStoreError
from .us_candles import fetch_us_daily_candles
from .us_finnhub import get_finnhub_company_overview


def get_technical_indicators(
    ticker: str,
    curr_date: str | None = None,
    *,
    period: str = "6mo",
) -> str:
    """open-trading-api 일봉 OHLCV로 표준 지표(RSI/MACD/MA/Bollinger/ATR)를 계산해
    market 분석가가 읽을 markdown 블록으로 반환한다. 데이터가 없거나 너무 짧으면
    빈 문자열(신생 상장 등)을 반환한다."""
    try:
        hist = fetch_us_daily_candles(ticker, period=period, curr_date=curr_date)
    except CandleStoreError as exc:
        return f"<US technical indicators unavailable: {exc}>"
    except Exception:
        return ""
    indicators = compute_technical_indicators(hist)
    return build_technical_indicators_block(
        indicators, ticker=ticker.upper(), source_label="core history-cache (LS daily)"
    )


def get_fundamentals(
    ticker: str,
    curr_date: str | None = None,
    *,
    max_fields: int | None = None,
) -> str:
    return get_finnhub_company_overview(
        ticker,
        curr_date,
        max_fields=max_fields,
    )
