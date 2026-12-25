from __future__ import annotations

from datetime import UTC, date, datetime, timedelta

from mtd_shared.dates import (
    filter_window,
    parse_date_formats,
    parse_ymd_date,
    parse_ymd_datetime,
    seven_days_back,
    within_window,
)


def test_parse_ymd_datetime_and_date() -> None:
    assert parse_ymd_datetime("2026-08-28") == datetime(2026, 8, 28)
    assert parse_ymd_datetime("20260828") == datetime(2026, 8, 28)
    assert parse_ymd_datetime("") is None
    assert parse_ymd_datetime("bad") is None
    assert parse_ymd_date("2026-08-28") == date(2026, 8, 28)
    assert parse_ymd_date(date(2026, 8, 28)) == date(2026, 8, 28)
    assert parse_ymd_date(None) is None
    assert type(parse_ymd_date("2026-08-28")) is date


def test_parse_date_formats() -> None:
    assert parse_date_formats("08/28/2026", ("%m/%d/%Y",)) == date(2026, 8, 28)
    assert parse_date_formats("bad", ("%m/%d/%Y",)) is None


def test_seven_days_back() -> None:
    assert seven_days_back("2026-08-28") == "2026-08-21"


def test_within_window_half_open_and_undated() -> None:
    start = datetime(2026, 5, 5)
    end = datetime(2026, 5, 9)
    assert within_window(datetime(2026, 5, 5, tzinfo=UTC), start, end) is True
    assert (
        within_window(datetime(2026, 5, 9, 23, 59, tzinfo=UTC), start, end)
        is True
    )
    assert (
        within_window(datetime(2026, 5, 10, tzinfo=UTC), start, end) is False
    )
    now = datetime.now(UTC).replace(tzinfo=None)
    assert within_window(None, now - timedelta(days=1), now) is True
    old_end = datetime(2020, 1, 2)
    assert within_window(None, datetime(2020, 1, 1), old_end) is False


def test_filter_window_keeps_in_range_items() -> None:
    items = [
        {"when": datetime(2026, 6, 10, tzinfo=UTC), "id": "old"},
        {"when": datetime(2026, 6, 11, 23, 59, tzinfo=UTC), "id": "mid"},
        {"when": datetime(2026, 6, 12, tzinfo=UTC), "id": "next"},
        {"when": None, "id": "undated"},
    ]
    filtered = filter_window(
        items,
        "2026-06-11",
        "2026-06-11",
        published_at=lambda item: item["when"],
    )
    assert [item["id"] for item in filtered] == ["mid"]
    assert filter_window(items, None, None, published_at=lambda i: i["when"]) == items
