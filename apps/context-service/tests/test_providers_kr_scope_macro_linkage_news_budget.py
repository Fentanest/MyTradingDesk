from __future__ import annotations

from kr_macro_linkage_scope_support import capture_us_macro_linkage_kwargs


def test_build_kr_news_scope_passes_full_us_macro_linkage_table_budget(monkeypatch):
    captured = capture_us_macro_linkage_kwargs(monkeypatch, scope="news")

    assert captured["analysis_date"] == "2026-05-23"
    # 상관·베타 계산 창은 번들과 동일하게 유지하고, 표 행 수만 패널에서 넓어진다.
    assert captured["look_back_days"] == 365
    assert captured["rolling_window"] == 60
    assert captured["max_table_rows"] == 20
