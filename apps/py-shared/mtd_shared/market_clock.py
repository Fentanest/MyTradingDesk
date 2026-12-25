"""Canonical market wall-clock zones and UTC timestamp helpers."""

from __future__ import annotations

from collections.abc import Callable
from datetime import UTC, date, datetime
from zoneinfo import ZoneInfo

KST = ZoneInfo("Asia/Seoul")
ET = ZoneInfo("America/New_York")

MARKET_ZONES = {
    "kr": KST,
    "us": ET,
}

DEFAULT_ZONE_KEY = "kr"


def market_zone(market_profile: str | None) -> ZoneInfo:
    """Return the wall-clock zone for ``market_profile`` (defaults to KR)."""
    key = (market_profile or "").strip().lower()
    return MARKET_ZONES.get(key, MARKET_ZONES[DEFAULT_ZONE_KEY])


def market_now(
    market_profile: str | None,
    *,
    now_fn: Callable[[ZoneInfo], datetime] | None = None,
) -> datetime:
    """Current tz-aware wall-clock instant for the selected market."""
    clock = now_fn or datetime.now
    return clock(market_zone(market_profile))


def market_today(
    market_profile: str | None,
    *,
    now_fn: Callable[[ZoneInfo], datetime] | None = None,
) -> date:
    return market_now(market_profile, now_fn=now_fn).date()


def market_today_iso(
    market_profile: str | None,
    *,
    now: datetime | None = None,
) -> str:
    """Return the market's today as ``YYYY-MM-DD``.

    ``now`` must be timezone-aware. Without it the real clock is used.
    """
    if now is None:
        return market_today(market_profile).isoformat()
    if now.tzinfo is None:
        raise ValueError(
            "market_today_iso(now=...) 는 tz-aware 여야 한다 — naive 는 존이 없다"
        )
    return now.astimezone(market_zone(market_profile)).date().isoformat()


def kst_now(
    *,
    now_fn: Callable[[ZoneInfo], datetime] | None = None,
) -> datetime:
    """Current tz-aware KST wall-clock instant."""
    clock = now_fn or datetime.now
    return clock(KST)


def kst_today(
    *,
    now_fn: Callable[[ZoneInfo], datetime] | None = None,
) -> date:
    return kst_now(now_fn=now_fn).date()


def kst_naive_now(
    *,
    now_fn: Callable[[ZoneInfo], datetime] | None = None,
) -> datetime:
    """Current KST wall-clock instant as a naive datetime."""
    return kst_now(now_fn=now_fn).replace(tzinfo=None)


def kst_today_compact(
    *,
    now_fn: Callable[[ZoneInfo], datetime] | None = None,
) -> str:
    """KST date as ``YYYYMMDD``."""
    return kst_now(now_fn=now_fn).strftime("%Y%m%d")


def et_now(
    *,
    now_fn: Callable[[ZoneInfo], datetime] | None = None,
) -> datetime:
    """Current tz-aware ET wall-clock instant (DST aware)."""
    clock = now_fn or datetime.now
    return clock(ET)


def utc_now(
    *,
    now_fn: Callable[[ZoneInfo], datetime] | None = None,
) -> datetime:
    clock = now_fn or datetime.now
    return clock(UTC)


def iso_utc(
    value: datetime,
    *,
    require_aware: bool = False,
    drop_microseconds: bool = True,
) -> str:
    """Format ``value`` as UTC ISO-8601 with a ``Z`` suffix."""
    if require_aware and value.utcoffset() is None:
        raise ValueError("timestamps require an explicit timezone")
    current = (
        value.replace(tzinfo=UTC)
        if value.utcoffset() is None
        else value.astimezone(UTC)
    )
    if drop_microseconds:
        current = current.replace(microsecond=0)
    return current.isoformat().replace("+00:00", "Z")


__all__ = [
    "DEFAULT_ZONE_KEY",
    "ET",
    "KST",
    "MARKET_ZONES",
    "et_now",
    "iso_utc",
    "kst_naive_now",
    "kst_now",
    "kst_today",
    "kst_today_compact",
    "market_now",
    "market_today",
    "market_today_iso",
    "market_zone",
    "utc_now",
]
