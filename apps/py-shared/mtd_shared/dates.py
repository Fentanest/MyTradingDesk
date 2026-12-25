"""Pure date-string parsing and window-filtering helpers."""

from __future__ import annotations

from collections.abc import Callable, Iterable, Sequence
from datetime import UTC, date, datetime, timedelta
from typing import Any

_DATE_FORMATS = ("%Y-%m-%d", "%Y%m%d")


def parse_ymd_datetime(raw: Any) -> datetime | None:
    """Parse ``YYYY-MM-DD`` or ``YYYYMMDD`` into a naive datetime."""
    value = str(raw or "").strip()
    if not value:
        return None
    for fmt in _DATE_FORMATS:
        try:
            return datetime.strptime(value, fmt)
        except ValueError:
            continue
    return None


def parse_ymd_date(raw: Any) -> date | None:
    """Parse ``YYYY-MM-DD`` or ``YYYYMMDD`` into a date."""
    if raw in (None, ""):
        return None
    if isinstance(raw, date) and not isinstance(raw, datetime):
        return raw
    parsed = parse_ymd_datetime(raw)
    return parsed.date() if parsed is not None else None


def parse_date_formats(
    raw: Any,
    formats: Sequence[str],
) -> date | None:
    """Try each ``strptime`` format and return the parsed date, or None."""
    text = str(raw or "").strip()
    for pattern in formats:
        try:
            return datetime.strptime(text, pattern).date()
        except ValueError:
            continue
    return None


def seven_days_back(value: str, *, days: int = 7) -> str:
    """Return ``value`` (``YYYY-MM-DD``) shifted back by ``days`` days."""
    return (
        datetime.strptime(value, "%Y-%m-%d") - timedelta(days=days)
    ).strftime("%Y-%m-%d")


def to_utc(dt: datetime) -> datetime:
    """Normalize a datetime to UTC-aware; a naive value is assumed UTC."""
    return dt.replace(tzinfo=UTC) if dt.tzinfo is None else dt.astimezone(UTC)


def within_window(
    pub_dt: datetime | None,
    start_dt: datetime,
    end_dt: datetime,
) -> bool:
    """Whether an item belongs in the half-open window ``[start, end + 1 day)``.

    ``pub_dt`` None means undated: kept only when the window reaches the present.
    """
    end = to_utc(end_dt)
    if pub_dt is not None:
        return to_utc(start_dt) <= to_utc(pub_dt) < end + timedelta(days=1)
    return end >= datetime.now(UTC) - timedelta(days=1)


def filter_window[T](
    items: Iterable[T],
    start_date: str | None,
    end_date: str | None,
    *,
    published_at: Callable[[T], datetime | None],
) -> list[T]:
    """Keep only items published inside ``[start_date, end_date]``."""
    if not (start_date and end_date):
        return list(items)
    start_dt = parse_ymd_datetime(start_date)
    end_dt = parse_ymd_datetime(end_date)
    if start_dt is None or end_dt is None:
        return list(items)
    return [
        item
        for item in items
        if within_window(published_at(item), start_dt, end_dt)
    ]


__all__ = [
    "filter_window",
    "parse_date_formats",
    "parse_ymd_date",
    "parse_ymd_datetime",
    "seven_days_back",
    "to_utc",
    "within_window",
]
