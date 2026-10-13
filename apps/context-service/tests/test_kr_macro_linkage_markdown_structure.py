"""렌더 계약 — 헤더/표/통계표/요약/월별 섹션이 기대한 형태로 나오는지."""

from __future__ import annotations

from kr_macro_linkage_test_support import (
    ANALYSIS_DATE,
    monthly_points,
    render_linkage,
    table_dates,
    table_header,
)


def test_block_has_the_expected_sections():
    block = render_linkage(monthly=monthly_points())

    assert block.startswith("## 미국 매크로 → 국장 파급 (US-KR macro linkage)")
    assert "### 1. 정렬된 시계열" in block
    assert "### 2. 민감도 통계" in block
    assert "### 3. 창 전체 변화 요약" in block
    assert "### 4. 월별 미국 매크로" in block


def test_header_states_window_units_and_coverage():
    block = render_linkage()

    assert f"- 기준일: {ANALYSIS_DATE}" in block
    assert "- 창: 2025-07-27 ~ 2026-07-27 (look_back_days=365), 롤링 창 60 거래일" in block
    assert "- 일간 변화 단위: KOSPI/KOSDAQ/USDKRW/DXY/VIX = %, UST10Y/KTB10Y/UST10Y2Y = %p" in block
    assert "- 확보 시리즈: KOSPI, KOSDAQ, USDKRW, KTB10Y, UST10Y, DXY, VIX, UST10Y2Y" in block
    assert "- 누락 시리즈: 없음" in block


def test_time_series_table_shape_follows_max_table_rows():
    block = render_linkage(max_table_rows=7)

    assert table_header(block) == ["KOSPI", "KOSDAQ", "USDKRW", "KTB10Y", "UST10Y", "DXY", "VIX"]
    dates = table_dates(block)
    assert len(dates) == 7
    assert dates == sorted(dates)
    assert dates[-1] == ANALYSIS_DATE


def test_window_change_summary_lists_every_series():
    block = render_linkage()
    summary = block.split("### 3.")[1].split("### 4.")[0]

    for name in ("KOSPI", "KOSDAQ", "USDKRW", "KTB10Y", "UST10Y", "DXY", "VIX", "UST10Y2Y"):
        assert f"| {name} |" in summary
    # 금리 시리즈의 변화는 %p 로 표기한다.
    assert "%p |" in summary


def test_monthly_section_reports_levels_and_yoy():
    block = render_linkage(monthly=monthly_points())
    monthly_section = block.split("### 4.")[1]

    assert "FEDFUNDS: 3.850 (2026-07-01)" in monthly_section
    assert "YoY" in monthly_section
    assert "CPI:" in monthly_section


def test_monthly_section_degrades_when_absent():
    block = render_linkage()

    assert "- (월별 시리즈 없음)" in block


def test_negligible_changes_never_render_as_negative_zero():
    block = render_linkage()

    assert "-0.00 " not in block
    assert "-0.00%" not in block
    assert "-0.000%p" not in block
