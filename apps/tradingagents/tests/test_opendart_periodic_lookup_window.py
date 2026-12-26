from __future__ import annotations

from tradingagents.dataflows import opendart


def test_opendart_periodic_lookup_window_clamps_leap_day() -> None:
    assert opendart._periodic_lookup_window("2024-02-29") == (
        "2023-02-28",
        "2024-02-29",
    )
