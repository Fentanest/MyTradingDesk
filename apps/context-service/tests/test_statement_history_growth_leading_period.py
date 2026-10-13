"""성장률 첫 구간이 비지 않아야 한다 — 사용자가 보는 구간은 다 그려져야 한다.

같은 화면의 수익성 추이는 그 구간이 그려지는데 성장성만 비면, 사용자에게는 **자료가
없는 것처럼** 보인다. 실제로는 DART 가 7개 사업연도를 주고 있었고 우리가 먼저 잘라
비교 대상을 버린 것이었다.
"""

from __future__ import annotations

import pandas as pd

from service.providers.adapters import statement_history as sh


def _annual_frame(years: range) -> pd.DataFrame:
    cols = [pd.Timestamp(f"{y}-12-31") for y in years]
    rows = {
        "매출액": [100 * (1.1 ** i) for i in range(len(cols))],
        "영업이익": [10 * (1.2 ** i) for i in range(len(cols))],
        "순이익": [8 * (1.15 ** i) for i in range(len(cols))],
    }
    return pd.DataFrame(rows, index=cols).T * 1_000_000


def _growth_group(frame: pd.DataFrame) -> dict:
    aligned, columns = sh._unify_statement_columns(
        {"income": frame}, max_periods=sh._fetch_periods_for("annual")
    )
    periods = [sh._format_annual_label(c) for c in columns]
    metrics = sh._statement_metric_map(
        aligned["income"], sh._STATEMENT_GROUP_SPECS["income"]["rows"]
    )
    groups = sh._build_ratio_groups(metrics, granularity="annual", periods=periods)
    growth = next(g for g in groups if g["id"].startswith("growth"))
    return sh._trim_group_to_display(growth, "annual")


def test_leading_growth_period_is_filled_when_history_allows():
    # DART 가 실제로 주는 범위(7개 사업연도)와 같은 폭.
    trimmed = _growth_group(_annual_frame(range(2020, 2027)))

    assert len(trimmed["periods"]) == sh._MAX_ANNUAL_PERIODS
    for row in trimmed["rows"]:
        assert len(row["values"]) == len(trimmed["periods"]), "축과 값 길이가 다르다"
        assert row["values"][0] is not None, f"{row['label']} 첫 구간이 비었다"


def test_leading_period_still_empty_when_no_earlier_data():
    """비교 대상이 정말 없으면 비는 것이 맞다 — 지어내지 않는다."""
    trimmed = _growth_group(_annual_frame(range(2021, 2026)))

    assert len(trimmed["periods"]) == sh._MAX_ANNUAL_PERIODS
    for row in trimmed["rows"]:
        assert row["values"][0] is None, f"{row['label']} 이 없는 비교 대상을 지어냈다"


def test_fetch_window_covers_the_growth_lag():
    """계산용 창은 표시 개수 + lag 여야 한다."""
    for granularity, lag in sh._GROWTH_LAG_BY_GRANULARITY.items():
        assert (
            sh._fetch_periods_for(granularity)
            == sh._MAX_PERIODS_BY_GRANULARITY[granularity] + lag
        )
