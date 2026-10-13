from __future__ import annotations

from kr_thinkpool_snapshot_render_support import render_thinkpool_snapshot


def test_fetch_thinkpool_snapshot_can_skip_modules(monkeypatch):
    def fail_modules(_stock_code):
        raise AssertionError("modules fetch should be skipped")

    rendered = render_thinkpool_snapshot(
        monkeypatch,
        headline_date="2026-05-23",
        modules_fetch=fail_modules,
        headline_limit=1,
        module_limit=0,
        include_modules=False,
    )

    assert "## ThinkPool issue / news / report snapshot for 005930.KS" in rendered
    assert "ThinkPool analysis modules" not in rendered
    assert "Key issues: 반도체" in rendered
