from __future__ import annotations

from kr_broker_reports_test_support import render_kr_broker_reports


def test_get_broker_reports_renders_naver_research_rows(monkeypatch):
    rendered = render_kr_broker_reports(monkeypatch)

    assert "Korean broker research reports for 005930.KS" in rendered
    assert "반도체 업황 점검" in rendered
    assert "미래에셋증권" in rendered
    assert "리포트 요약" in rendered
