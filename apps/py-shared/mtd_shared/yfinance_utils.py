"""Pure yfinance value parsing, frame flattening, and rate-limit retry helpers.

No ``yfinance`` or HTTP client is imported here. Callers inject their own
rate-limit predicate and sleep function so the retry loop stays pure and
testable.
"""

from __future__ import annotations

import logging
import math
import time
from collections.abc import Callable
from typing import Any

logger = logging.getLogger(__name__)


def safe_int(value: Any) -> int:
    """Comma-tolerant number to int; missing/invalid values become zero."""
    if value is None:
        return 0
    try:
        text = str(value).replace(",", "").strip()
        if not text:
            return 0
        return int(float(text))
    except Exception:
        return 0


def safe_float(value: Any) -> float:
    """Comma-tolerant number to float; missing/invalid values become zero."""
    if value is None:
        return 0.0
    try:
        text = str(value).replace(",", "").strip()
        if not text:
            return 0.0
        return float(text)
    except Exception:
        return 0.0


def safe_scalar(value: Any) -> str:
    """Render a scalar for markdown; missing/NaN becomes ``-``."""
    if value is None:
        return "-"
    if isinstance(value, float):
        if math.isnan(value):
            return "-"
        return f"{value}"
    return str(value)


def flatten_columns(df: Any) -> list[str]:
    """Flatten pandas MultiIndex column tuples into single display strings."""
    flattened: list[str] = []
    for col in df.columns:
        if isinstance(col, tuple):
            flattened.append(
                " ".join(
                    str(part) for part in col if part and str(part) != "nan"
                ).strip()
            )
        else:
            flattened.append(str(col).strip())
    return flattened


def _is_yf_rate_limit_error(exc: BaseException) -> bool:
    return any(
        cls.__name__ == "YFRateLimitError" for cls in type(exc).__mro__
    )


def yf_retry(
    func: Callable[[], Any],
    max_retries: int = 3,
    base_delay: float = 2.0,
    *,
    sleep_fn: Callable[[float], None] | None = None,
    is_rate_limit_fn: Callable[[BaseException], bool] | None = None,
    logger: logging.Logger | None = None,
) -> Any:
    """Execute a yfinance call with exponential backoff on rate limits.

    Other exceptions propagate immediately. ``is_rate_limit_fn`` and
    ``sleep_fn`` default to matching an exception named ``YFRateLimitError``
    and ``time.sleep`` so there is no dependency on yfinance itself.
    """
    sleep = sleep_fn or time.sleep
    is_rate_limit = is_rate_limit_fn or _is_yf_rate_limit_error
    log = logger or globals()["logger"]
    for attempt in range(max_retries + 1):
        try:
            return func()
        except BaseException as exc:
            if not is_rate_limit(exc):
                raise
            if attempt >= max_retries:
                raise
            delay = base_delay * (2**attempt)
            log.warning(
                "Yahoo Finance rate limited, retrying in %.0fs (attempt %s/%s)",
                delay,
                attempt + 1,
                max_retries,
            )
            sleep(delay)


__all__ = [
    "flatten_columns",
    "safe_float",
    "safe_int",
    "safe_scalar",
    "yf_retry",
]
