"""Run/event instants use UTC ISO, independently of the container TZ.

Legacy wall times have no recorded source zone; never attach a guessed zone.
"""
from __future__ import annotations

from datetime import datetime, timezone


def utc_now() -> datetime:
    return datetime.now(timezone.utc)


def iso_timestamp(value: datetime) -> str:
    if value.utcoffset() is None:
        raise ValueError("Runtime timestamps require an explicit timezone")
    return value.astimezone(timezone.utc).isoformat(timespec="seconds").replace("+00:00", "Z")


def restore_timestamp(value: object) -> str | None:
    if not isinstance(value, str):
        return None
    try:
        parsed = datetime.fromisoformat(value.replace("Z", "+00:00"))
        return iso_timestamp(parsed)
    except ValueError:
        return None
