"""미국 변수 시차 정렬 — 국장 t일은 t-1일 미국 세션까지만 반영할 수 있다."""

from __future__ import annotations

from kr_macro_linkage_test_support import build_series, render_linkage, stat_rows


def test_lagged_relation_is_recovered_only_with_us_lag():
    series = build_series(lag_relation=True)

    lagged = stat_rows(render_linkage(series=series, us_lag_days=1))["ΔKOSPI ~ ΔUST10Y"]
    same_day = stat_rows(render_linkage(series=series, us_lag_days=0))["ΔKOSPI ~ ΔUST10Y"]

    # 실제 관계가 1거래일 시차일 때만 상관 1 / 베타 2 가 복원된다.
    assert lagged[3] == "+1.000"
    assert lagged[5] == "+2.000"
    assert lagged[7] == "60/118"

    # 동시점 정렬은 같은 데이터에서 전혀 다른 답을 낸다 — 시차가 실제로 작동한다는 증거.
    assert same_day[3] != "+1.000"
    assert same_day[5] != "+2.000"


def test_header_states_the_applied_lag():
    lagged = render_linkage(us_lag_days=1)
    same_day = render_linkage(us_lag_days=0)

    assert "1 거래일 시차 적용" in lagged
    assert "미국 변수 시차 없음(동시점 정렬)." in same_day
