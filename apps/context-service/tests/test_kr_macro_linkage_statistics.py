"""상관·베타가 수학적으로 옳은 값을 내는지 — 이 작업에서 가장 중요한 검증."""

from __future__ import annotations

import numpy as np
import pytest

from service.providers.adapters.kr_macro_linkage import _ols_beta

from kr_macro_linkage_test_support import render_linkage, stat_rows


# 완전 공선 데이터에서 기대되는 (전체상관, 전체베타, 베타단위).
EXPECTED = {
    "ΔKOSPI ~ ΔUST10Y": ("+1.000", "+2.000", "%/%p"),
    "ΔKOSPI ~ ΔDXY": ("+1.000", "+2.000", "%/%"),
    "ΔKOSPI ~ ΔVIX": ("-1.000", "-0.500", "%/%"),
    "ΔKOSDAQ ~ ΔUST10Y": ("+1.000", "+3.000", "%/%p"),
    "ΔKOSDAQ ~ ΔDXY": ("+1.000", "+3.000", "%/%"),
    "ΔKOSDAQ ~ ΔVIX": ("-1.000", "-0.750", "%/%"),
    "ΔUSDKRW ~ ΔDXY": ("+1.000", "+0.500", "%/%"),
    "ΔKOSPI ~ ΔUSDKRW": ("+1.000", "+4.000", "%/%"),
    "ΔKOSDAQ ~ ΔUSDKRW": ("+1.000", "+6.000", "%/%"),
    "ΔKTB10Y ~ ΔUST10Y": ("+1.000", "+0.400", "%p/%p"),
}


def test_pair_statistics_recover_exact_correlation_and_beta():
    rows = stat_rows(render_linkage())

    assert set(rows) == set(EXPECTED)
    for label, (corr, beta, unit) in EXPECTED.items():
        cells = rows[label]
        assert cells[1] == corr, f"{label} 롤링상관"
        assert cells[3] == corr, f"{label} 전체상관"
        assert cells[4] == beta, f"{label} 베타(최근)"
        assert cells[5] == beta, f"{label} 베타(전체)"
        assert cells[6] == unit, f"{label} 베타 단위"
        assert cells[7] == "60/119", f"{label} 표본 수"


def test_rolling_correlation_range_is_reported():
    rows = stat_rows(render_linkage())

    assert rows["ΔKOSPI ~ ΔUST10Y"][2] == "+1.000 ~ +1.000"
    assert rows["ΔKOSPI ~ ΔVIX"][2] == "-1.000 ~ -1.000"


def test_ols_beta_is_the_regression_slope():
    x = np.array([1.0, 2.0, 3.0, 4.0, 5.0])

    assert _ols_beta(x, 2.0 * x + 7.0) == pytest.approx(2.0)
    assert _ols_beta(x, -0.5 * x) == pytest.approx(-0.5)
    # 설명변수 분산이 0 이면 기울기는 정의되지 않는다.
    assert np.isnan(_ols_beta(np.array([3.0, 3.0, 3.0]), np.array([1.0, 2.0, 3.0])))
