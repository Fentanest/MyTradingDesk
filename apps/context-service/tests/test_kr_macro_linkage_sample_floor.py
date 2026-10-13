"""표본이 모자라면 숫자를 지어내지 말고 '표본 부족'으로 남긴다."""

from __future__ import annotations

from service.providers.adapters.kr_macro_linkage import MIN_STAT_SAMPLES

from kr_macro_linkage_test_support import build_series, render_linkage, stat_rows


def test_short_window_reports_insufficient_samples():
    # 관측 15일 -> 일간 변화 14개 (< MIN_STAT_SAMPLES)
    rows = stat_rows(render_linkage(series=build_series(days_count=15)))

    assert rows, "쌍 자체는 나열되어야 한다"
    for label, cells in rows.items():
        assert cells[1] == "표본 부족", label
        assert cells[2:6] == ["-", "-", "-", "-"], label
        # 통계는 숨기되 확보된 표본 수는 그대로 보여준다. 0 으로 찍으면
        # 프롬프트가 "관측이 아예 없다"로 읽는다(실제로는 14개 있다).
        assert cells[7] == f"{MIN_STAT_SAMPLES - 6}/{MIN_STAT_SAMPLES - 6}", label


def test_exactly_at_the_floor_produces_statistics():
    rows = stat_rows(render_linkage(series=build_series(days_count=MIN_STAT_SAMPLES + 1)))

    cells = rows["ΔKOSPI ~ ΔUST10Y"]
    assert cells[3] == "+1.000"
    assert cells[5] == "+2.000"
    assert cells[7] == f"{MIN_STAT_SAMPLES}/{MIN_STAT_SAMPLES}"


def test_a_window_below_the_floor_hides_the_rolling_range_too():
    """창 자체가 최소 표본 미만이면 롤링 범위도 내지 않는다.

    통계는 '표본 부족'으로 숨기면서 같은 창으로 계산한 범위만 찍으면
    블록 헤더의 "n < MIN_STAT_SAMPLES 이면 통계 없음" 진술과 어긋난다.
    """
    rows = stat_rows(
        render_linkage(series=build_series(days_count=120), rolling_window=MIN_STAT_SAMPLES - 5)
    )

    cells = rows["ΔKOSPI ~ ΔUST10Y"]
    # 전체창 통계(119 표본)는 정상 산출되지만,
    assert cells[3] == "+1.000"
    assert cells[5] == "+2.000"
    # 최근 창은 15 표본이라 숨긴다 — 그러면 같은 창으로 만든 범위도 숨겨야 한다.
    assert cells[1] == "-", "롤링상관(최근)은 표본 미달이므로 숨긴다"
    assert cells[2] == "-", "롤링 범위도 함께 숨겨야 한다"
