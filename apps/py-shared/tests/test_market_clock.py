from __future__ import annotations

from datetime import UTC, date, datetime, timedelta

import pytest

from mtd_shared.market_clock import (
    DEFAULT_ZONE_KEY,
    ET,
    KST,
    MARKET_ZONES,
    et_now,
    iso_utc,
    kst_naive_now,
    kst_now,
    kst_today,
    kst_today_compact,
    market_now,
    market_today,
    market_today_iso,
    market_zone,
    utc_now,
)


def test_zones_and_market_profile_selection() -> None:
    assert KST.key == "Asia/Seoul"
    assert ET.key == "America/New_York"
    assert MARKET_ZONES == {"kr": KST, "us": ET}
    assert DEFAULT_ZONE_KEY == "kr"
    assert market_zone("us") is ET
    assert market_zone(" US ") is ET
    assert market_zone("kr") is KST
    assert market_zone("auto") is KST
    assert market_zone(None) is KST


def test_market_today_iso_with_injected_now() -> None:
    instant = datetime(2026, 10, 20, 15, 30, tzinfo=UTC)
    assert market_today_iso("kr", now=instant) == "2026-10-21"
    assert market_today_iso("us", now=instant) == "2026-10-20"
    assert market_today_iso("auto", now=instant) == "2026-10-21"
    with pytest.raises(ValueError):
        market_today_iso("kr", now=datetime(2026, 10, 20, 15, 30))


def test_clock_helpers_are_timezone_stable_for_utc_plus_9() -> None:
    expected = (datetime.now(UTC) + timedelta(hours=9)).strftime("%Y%m%d")
    assert kst_today_compact() == expected
    assert kst_now().tzinfo is KST
    assert kst_today() == kst_now().date()
    naive = kst_naive_now()
    assert naive.tzinfo is None
    assert abs(
        (naive - (datetime.now(UTC) + timedelta(hours=9)).replace(tzinfo=None)).total_seconds()
    ) < 5
    assert et_now().tzinfo is ET
    assert market_now("kr").tzinfo is KST
    assert isinstance(market_today("us"), date)
    assert utc_now().tzinfo is UTC


def test_iso_utc_formats_and_naive_policy() -> None:
    aware = datetime(2026, 8, 28, 9, 30, 15, 123456, tzinfo=UTC)
    assert iso_utc(aware) == "2026-08-28T09:30:15Z"
    assert iso_utc(aware, drop_microseconds=False) == (
        "2026-08-28T09:30:15.123456Z"
    )
    assert iso_utc(datetime(2026, 8, 28, 9, 30)) == "2026-08-28T09:30:00Z"
    with pytest.raises(ValueError):
        iso_utc(datetime(2026, 8, 28, 9, 30), require_aware=True)
