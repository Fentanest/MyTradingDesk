from .korea_sources_thinkpool_discussion_test_support import render_thinkpool_stock_discussion


def test_fetch_thinkpool_stock_discussion_renders_list_metadata(monkeypatch):
    result = render_thinkpool_stock_discussion(monkeypatch)

    assert "ThinkPool stock discussion for 005930.KS" in result
    assert '[투데이리포트]삼성전자, "구조적 성장에 초점…" BUY-NH투자증권' in result
    assert "Writer: 데이리포트" in result
    assert "2026-05-22 09:36" in result
    assert "Views / Recs / Opposes / Comments: 55 / 0 / 0 / 1" in result

