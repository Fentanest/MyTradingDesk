"""Shared timestamp and Decimal parsers for provider adapters."""

from __future__ import annotations

from collections.abc import Mapping
from datetime import UTC, datetime
from decimal import Decimal, InvalidOperation
from typing import Any


def parse_utc_time(value: Any) -> datetime | None:
    raw = str(value or "").strip()
    if not raw:
        return None
    try:
        parsed = datetime.fromisoformat(raw.replace("Z", "+00:00"))
    except ValueError:
        return None
    return parsed.replace(tzinfo=UTC) if parsed.tzinfo is None else parsed.astimezone(UTC)


def parse_end_date(event: Mapping[str, Any]) -> datetime | None:
    raw = str(event.get("endDate") or "")
    if not raw:
        return None
    return parse_utc_time(raw)


def parse_decimal(value: Any) -> Decimal | None:
    if value in (None, ""):
        return None
    try:
        parsed = Decimal(str(value))
    except (InvalidOperation, ValueError):
        return None
    return parsed if parsed.is_finite() else None


def parse_probability(value: Any) -> Decimal | None:
    parsed = parse_decimal(value)
    return parsed if parsed is not None and Decimal(0) <= parsed <= Decimal(1) else None
