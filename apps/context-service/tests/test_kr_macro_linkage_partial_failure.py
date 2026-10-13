"""부분 실패 — 소스 하나가 죽어도 나머지로 계속 가고, 전부 죽으면 한 줄 플레이스홀더."""

from __future__ import annotations

from service.providers.adapters.kr_macro_linkage import (
    UNAVAILABLE_PREFIX,
    fetch_us_kr_macro_linkage,
)

from kr_macro_linkage_test_support import (
    ANALYSIS_DATE,
    build_series,
    bundle_fetcher,
    raising_fetcher,
    render_linkage,
    split_bundles,
    stat_rows,
    table_header,
)


def test_fred_down_keeps_domestic_series_and_pairs():
    block = render_linkage(drop_us=True)

    assert "UST10Y(FRED): HTTPError" in block
    assert "- 확보 시리즈: KOSPI, KOSDAQ, USDKRW, KTB10Y" in block
    assert set(stat_rows(block)) == {"ΔKOSPI ~ ΔUSDKRW", "ΔKOSDAQ ~ ΔUSDKRW"}
    # 살아남은 쌍의 통계는 그대로여야 한다.
    assert stat_rows(block)["ΔKOSPI ~ ΔUSDKRW"][5] == "+4.000"


def test_ecos_down_keeps_us_pairs():
    block = render_linkage(drop_rates=True)

    assert "USDKRW(ECOS): Timeout" in block
    assert table_header(block) == ["KOSPI", "KOSDAQ", "UST10Y", "DXY", "VIX"]
    assert set(stat_rows(block)) == {
        "ΔKOSPI ~ ΔUST10Y",
        "ΔKOSPI ~ ΔDXY",
        "ΔKOSPI ~ ΔVIX",
        "ΔKOSDAQ ~ ΔUST10Y",
        "ΔKOSDAQ ~ ΔDXY",
        "ΔKOSDAQ ~ ΔVIX",
    }
    assert stat_rows(block)["ΔKOSPI ~ ΔUST10Y"][5] == "+2.000"


def test_index_source_down_falls_back_to_the_fx_axis():
    block = render_linkage(drop_index=True)

    assert "KOSPI(yfinance): YFRateLimitError" in block
    assert set(stat_rows(block)) == {"ΔUSDKRW ~ ΔDXY", "ΔKTB10Y ~ ΔUST10Y"}


def test_all_sources_down_returns_single_line_placeholder():
    block = render_linkage(drop_us=True, drop_index=True, drop_rates=True)

    assert block.startswith(UNAVAILABLE_PREFIX)
    assert block.endswith(">")
    assert "\n" not in block


def test_raising_fetcher_never_escapes():
    us, index, rates = split_bundles(build_series())

    block = fetch_us_kr_macro_linkage(
        analysis_date=ANALYSIS_DATE,
        us_lag_days=0,
        fetch_us_macro_fn=raising_fetcher(RuntimeError("boom")),
        fetch_kr_index_fn=bundle_fetcher(index),
        fetch_kr_rates_fn=bundle_fetcher(rates),
    )

    assert "US macro (FRED): RuntimeError" in block
    assert stat_rows(block)["ΔKOSPI ~ ΔUSDKRW"][5] == "+4.000"


def test_invalid_analysis_date_returns_placeholder():
    block = fetch_us_kr_macro_linkage(analysis_date="not-a-date")

    assert block.startswith(UNAVAILABLE_PREFIX)
    assert "invalid analysis_date" in block


def test_one_unparsable_series_does_not_discard_the_others():
    """시리즈 하나의 날짜가 깨져도 나머지로 블록을 만든다.

    '하나가 죽어도 나머지로 계속 진행' 계약이 정규화 단계에서만 깨지던 회귀 가드.
    """
    series = build_series()
    series["VIX"] = [("not-a-date", 1.0), ("also-bad", 2.0)]

    block = render_linkage(series=series)

    assert not block.startswith(UNAVAILABLE_PREFIX)
    assert "ΔKOSPI ~ ΔUST10Y" in block
    assert "VIX" in block  # 누락 목록에 남아야 한다
