"""국장 종목 기술 지표 — 정본 캔들스토어 일봉으로 계산한다.

P4b 결론은 KRX/NXT 중 KRX 정규장 일봉을 기술지표의 단일 이력으로 쓰는 것이다.
yfinance 접미사 순회는 같은 종목에 별도 가격 권위를 만들므로 기각했다. 스토어 범위가
부족하면 provider가 E1 typed miss를 남기고 이 보조 블록만 비운다.
"""

from __future__ import annotations

import logging
from datetime import datetime

import pandas as pd

from ...domestic_stock_code import domestic_code_from_ticker
from ..indicators import (
    build_technical_indicators_block,
    compute_technical_indicators,
)
from ._clock import KST
from .candle_store import CandleStoreError, ContextCandleStore

logger = logging.getLogger(__name__)


def get_kr_technical_indicators(
    ticker: str,
    curr_date: str | None = None,
    *,
    period: str = "6mo",
) -> str:
    code = domestic_code_from_ticker(ticker)
    if not code:
        return "<KR technical indicators unavailable: invalid KR short code>"
    end = pd.Timestamp(curr_date or datetime.now(KST).date()).normalize()
    offsets = {"1mo": 1, "3mo": 3, "6mo": 6, "1y": 12, "2y": 24}
    months = offsets.get(period, 6)
    start = end - pd.DateOffset(months=months)
    try:
        history = ContextCandleStore().read_daily(
            code,
            start.date(),
            end.date(),
        )
    except CandleStoreError as exc:
        logger.warning("KR technical candle-store read failed for %s: %s", code, exc)
        return f"<KR technical indicators unavailable: {exc}>"
    return build_technical_indicators_block(
        compute_technical_indicators(history),
        ticker=code,
        source_label="core history-cache (KIS KRX daily)",
    )
