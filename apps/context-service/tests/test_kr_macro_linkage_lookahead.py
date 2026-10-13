"""룩어헤드 차단 — analysis_date 이후 관측치는 표에도 통계에도 들어가면 안 된다."""

from __future__ import annotations

from kr_macro_linkage_test_support import (
    ANALYSIS_DATE,
    build_series,
    extend_beyond,
    monthly_points,
    render_linkage,
    stat_rows,
    table_dates,
)


def _series_with_future_rows() -> dict[str, list[tuple[str, float]]]:
    series = build_series()
    return {name: extend_beyond(points, days_after=5) for name, points in series.items()}


def test_future_observations_never_reach_the_table():
    block = render_linkage(series=_series_with_future_rows())

    dates = table_dates(block)
    assert dates, "시계열 표가 비었다"
    assert max(dates) == ANALYSIS_DATE
    assert all(day <= ANALYSIS_DATE for day in dates)
    assert "2026-07-28" not in block


def test_future_observations_never_change_the_statistics():
    clean = stat_rows(render_linkage(series=build_series()))
    polluted = stat_rows(render_linkage(series=_series_with_future_rows()))

    assert polluted == clean


def test_future_monthly_observations_are_dropped():
    monthly = monthly_points()
    monthly["FEDFUNDS"] = monthly["FEDFUNDS"] + [("2026-08-01", 9.99)]

    block = render_linkage(monthly=monthly)

    assert "2026-08-01" not in block
    assert "9.99" not in block
