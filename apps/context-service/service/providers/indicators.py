"""시세 캔들(OHLCV)로 기술적 지표를 계산하는 시장 무관 유틸.

원본 TradingAgents의 market 분석가는 stockstats 기반 기술 지표(RSI/MACD/이동평균/
볼린저/ATR)를 기대한다. context-service는 그동안 이 블록을 제공하지 않아 분석가가
"기술적 지표 데이터는 컨텍스트에 직접 제공되지 않았다"며 대체 지표를 추론해야 했다.
이 모듈은 pandas만으로 표준 지표를 계산해 그 공백을 메운다(stockstats 의존성 불필요).

입력은 시간 오름차순 OHLCV가 담긴 pandas DataFrame이며, 컬럼은 대소문자 무관하게
open/high/low/close/volume 을 기대한다.
"""

from __future__ import annotations

from typing import Any

import numpy as np
import pandas as pd


def _column(frame: pd.DataFrame, name: str) -> pd.Series | None:
    for candidate in (name, name.capitalize(), name.upper()):
        if candidate in frame.columns:
            return pd.to_numeric(frame[candidate], errors="coerce")
    return None


def _rsi(close: pd.Series, period: int = 14) -> pd.Series:
    delta = close.diff()
    gain = delta.clip(lower=0.0)
    loss = -delta.clip(upper=0.0)
    avg_gain = gain.ewm(alpha=1 / period, min_periods=period, adjust=False).mean()
    avg_loss = loss.ewm(alpha=1 / period, min_periods=period, adjust=False).mean()
    rs = avg_gain / avg_loss.replace(0.0, np.nan)
    return 100 - (100 / (1 + rs))


def _macd(close: pd.Series) -> tuple[pd.Series, pd.Series, pd.Series]:
    ema_fast = close.ewm(span=12, adjust=False).mean()
    ema_slow = close.ewm(span=26, adjust=False).mean()
    macd_line = ema_fast - ema_slow
    signal = macd_line.ewm(span=9, adjust=False).mean()
    histogram = macd_line - signal
    return macd_line, signal, histogram


def _atr(high: pd.Series, low: pd.Series, close: pd.Series, period: int = 14) -> pd.Series:
    prev_close = close.shift(1)
    true_range = pd.concat(
        [
            (high - low),
            (high - prev_close).abs(),
            (low - prev_close).abs(),
        ],
        axis=1,
    ).max(axis=1)
    return true_range.ewm(alpha=1 / period, min_periods=period, adjust=False).mean()


def compute_technical_indicators(frame: pd.DataFrame) -> dict[str, Any] | None:
    """OHLCV DataFrame에서 최신 시점 기준 표준 기술 지표를 계산한다.

    데이터가 너무 짧거나 close 컬럼이 없으면 None을 반환한다(신생 상장 등).
    """
    if frame is None or frame.empty:
        return None
    close = _column(frame, "close")
    if close is None or close.dropna().shape[0] < 2:
        return None
    high = _column(frame, "high")
    low = _column(frame, "low")
    volume = _column(frame, "volume")

    bars = int(close.dropna().shape[0])
    last_close = float(close.dropna().iloc[-1])

    def _last(series: pd.Series) -> float | None:
        cleaned = series.dropna()
        if cleaned.empty:
            return None
        value = float(cleaned.iloc[-1])
        return value if np.isfinite(value) else None

    indicators: dict[str, Any] = {
        "bars": bars,
        "last_close": last_close,
        "rsi14": _last(_rsi(close, 14)),
    }

    macd_line, signal, histogram = _macd(close)
    indicators["macd"] = _last(macd_line)
    indicators["macd_signal"] = _last(signal)
    indicators["macd_hist"] = _last(histogram)

    for window in (5, 20, 60, 120):
        if bars >= window:
            indicators[f"sma{window}"] = _last(close.rolling(window).mean())
            indicators[f"ema{window}"] = _last(close.ewm(span=window, adjust=False).mean())

    if bars >= 20:
        mid = close.rolling(20).mean()
        std = close.rolling(20).std()
        indicators["bollinger_mid"] = _last(mid)
        indicators["bollinger_upper"] = _last(mid + 2 * std)
        indicators["bollinger_lower"] = _last(mid - 2 * std)

    if high is not None and low is not None and bars >= 15:
        indicators["atr14"] = _last(_atr(high, low, close, 14))

    if volume is not None:
        indicators["avg_volume20"] = _last(volume.rolling(min(20, bars)).mean())

    return indicators


def _fmt(value: float | None, digits: int = 2) -> str:
    if value is None or not np.isfinite(value):
        return "N/A"
    return f"{value:,.{digits}f}"


def build_technical_indicators_block(
    indicators: dict[str, Any] | None,
    *,
    ticker: str,
    source_label: str,
) -> str:
    """계산된 지표를 market 분석가가 읽을 markdown 블록으로 직렬화한다."""
    if not indicators:
        return ""
    bars = indicators.get("bars", 0)
    lines = [
        f"### Pre-computed technical indicators ({source_label}, {bars} bars)",
        f"- Symbol: {ticker}",
        f"- Last close: {_fmt(indicators.get('last_close'))}",
        f"- RSI(14): {_fmt(indicators.get('rsi14'))}",
        f"- MACD: {_fmt(indicators.get('macd'), 4)} / signal {_fmt(indicators.get('macd_signal'), 4)} / hist {_fmt(indicators.get('macd_hist'), 4)}",
    ]
    ma_parts = [
        f"{name.upper()} {_fmt(indicators.get(name))}"
        for name in ("sma5", "sma20", "sma60", "sma120")
        if indicators.get(name) is not None
    ]
    if ma_parts:
        lines.append("- Moving averages: " + ", ".join(ma_parts))
    if indicators.get("bollinger_mid") is not None:
        lines.append(
            "- Bollinger(20,2): "
            f"upper {_fmt(indicators.get('bollinger_upper'))}, "
            f"mid {_fmt(indicators.get('bollinger_mid'))}, "
            f"lower {_fmt(indicators.get('bollinger_lower'))}"
        )
    if indicators.get("atr14") is not None:
        lines.append(f"- ATR(14): {_fmt(indicators.get('atr14'))}")
    if indicators.get("avg_volume20") is not None:
        lines.append(f"- Avg volume(20): {_fmt(indicators.get('avg_volume20'), 0)}")
    if bars < 20:
        lines.append(
            f"- NOTE: only {bars} bars available (newly listed?); longer-window"
            " indicators are omitted and short-window values are noisy."
        )
    return "\n".join(lines)
