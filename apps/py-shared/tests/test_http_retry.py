from __future__ import annotations

from datetime import UTC, datetime, timedelta
from email.utils import format_datetime
from typing import ClassVar
from urllib.error import HTTPError

import pytest

from mtd_shared.http_retry import parse_retry_after_seconds


@pytest.mark.parametrize(
    ("raw", "expected"),
    [
        ("0", 0.0),
        ("0.0", 0.0),
        (0, 0.0),
        ("-5", 0.0),
        ("12", 12.0),
        (" 12.5 ", 12.5),
    ],
)
def test_numeric_retry_after_values(raw: object, expected: float) -> None:
    assert parse_retry_after_seconds({"Retry-After": raw}) == expected


@pytest.mark.parametrize(
    "source",
    [
        {},
        {"Retry-After": None},
        {"Retry-After": ""},
        {"Retry-After": "   "},
        {"Retry-After": "soon"},
        None,
        object(),
    ],
)
def test_missing_or_unparseable_retry_after_returns_none(source: object) -> None:
    assert parse_retry_after_seconds(source) is None


def test_cap_applies_to_numeric_and_http_date_values() -> None:
    assert parse_retry_after_seconds({"Retry-After": "600"}, cap_seconds=30.0) == 30.0

    future = format_datetime(datetime.now(UTC) + timedelta(hours=2), usegmt=True)
    assert parse_retry_after_seconds({"Retry-After": future}, cap_seconds=30.0) == 30.0


def test_exception_and_response_objects_read_their_headers() -> None:
    error = HTTPError("url", 429, "Too Many Requests", {"Retry-After": "0"}, None)
    assert parse_retry_after_seconds(error) == 0.0

    class Response:
        headers: ClassVar[dict[str, str]] = {"Retry-After": "7"}

    assert parse_retry_after_seconds(Response()) == 7.0


def test_http_date_fallback_is_clamped_to_non_negative_delay() -> None:
    future = format_datetime(datetime.now(UTC) + timedelta(seconds=20), usegmt=True)
    delay = parse_retry_after_seconds({"Retry-After": future})
    assert delay is not None
    assert 0.0 < delay <= 20.0

    past = format_datetime(datetime.now(UTC) - timedelta(seconds=20), usegmt=True)
    assert parse_retry_after_seconds({"Retry-After": past}) == 0.0
