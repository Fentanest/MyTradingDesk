"""발표 지연 시리즈 표기 — ffill 로 채운 '횡보'를 사실로 오해하지 않게 한다.

FRED DTWEXBGS(달러지수)는 며칠 늦게 공표돼 표에서 직전값으로 채워진다. 그 사실이
헤더에 드러나야 프롬프트가 "달러지수가 횡보 중"이라고 잘못 읽지 않는다.
"""

from __future__ import annotations

from kr_macro_linkage_test_support import build_series, render_linkage


def test_lagging_series_is_flagged_in_the_header():
    series = build_series()
    # DXY 만 마지막 4거래일치를 잘라 공표 지연 상황을 만든다.
    series["DXY"] = series["DXY"][:-4]

    block = render_linkage(series=series)

    assert "- 최신 관측 지연(표에서는 직전값으로 채움): DXY 2026-07-21(-6일)" in block


def test_no_note_when_every_series_is_current():
    assert "최신 관측 지연" not in render_linkage()
