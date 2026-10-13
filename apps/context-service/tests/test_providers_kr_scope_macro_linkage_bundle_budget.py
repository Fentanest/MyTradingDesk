from __future__ import annotations

from kr_macro_linkage_scope_support import capture_us_macro_linkage_kwargs


def test_build_kr_bundle_scope_passes_trimmed_us_macro_linkage_budget(monkeypatch):
    captured = capture_us_macro_linkage_kwargs(monkeypatch, scope="bundle")

    # 계약상 전부 키워드 인자여야 한다(룩어헤드 방지용 analysis_date 포함).
    assert captured["positional"] == ()
    assert captured["analysis_date"] == "2026-05-23"
    assert captured["look_back_days"] == 365
    assert captured["rolling_window"] == 60
    assert captured["max_table_rows"] == 12
