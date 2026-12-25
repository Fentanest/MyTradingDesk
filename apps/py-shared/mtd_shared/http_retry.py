"""Parse HTTP ``Retry-After`` headers shared by Reddit adapters."""

from __future__ import annotations

import math
from collections.abc import Mapping
from datetime import UTC, datetime
from email.utils import parsedate_to_datetime
from typing import Any


def _headers_from(source: Any) -> Any:
    if isinstance(source, Mapping) or (
        hasattr(source, "get") and not hasattr(source, "headers")
    ):
        return source
    return getattr(source, "headers", None)


def _parse_http_date(text: str, cap_seconds: float | None) -> float | None:
    try:
        when = parsedate_to_datetime(text)
    except (TypeError, ValueError, IndexError):
        return None
    if when is None:
        return None
    if when.tzinfo is None:
        when = when.replace(tzinfo=UTC)
    seconds = max(0.0, (when - datetime.now(UTC)).total_seconds())
    if cap_seconds is not None:
        seconds = min(seconds, cap_seconds)
    return seconds


def parse_retry_after_seconds(
    source: Any,
    *,
    cap_seconds: float | None = None,
) -> float | None:
    """Return seconds to wait from a ``Retry-After`` header, or ``None``.

    ``source`` may be an exception/response with a ``.headers`` mapping or a
    headers mapping directly. ``Retry-After: 0`` (and ``"0.0"`` / ``0``) is a
    valid immediate retry and returns ``0.0`` — never treat it as absent.
    Negative delays clamp to ``0.0``; valid HTTP-date values fall back to a
    delay relative to now, also clamped and capped.
    """
    headers = _headers_from(source)
    if headers is None or not hasattr(headers, "get"):
        return None
    raw = headers.get("Retry-After")
    if raw is None:
        return None
    text = str(raw).strip()
    if not text:
        return None

    try:
        parsed = float(text)
    except (TypeError, ValueError):
        return _parse_http_date(text, cap_seconds)

    if not math.isfinite(parsed):
        return _parse_http_date(text, cap_seconds)
    seconds = max(0.0, parsed)
    if cap_seconds is not None:
        seconds = min(seconds, cap_seconds)
    return seconds
