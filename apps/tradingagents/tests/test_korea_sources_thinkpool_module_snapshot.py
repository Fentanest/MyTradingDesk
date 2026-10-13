from .korea_sources_thinkpool_snapshot_test_support import render_thinkpool_issue_news_report_snapshot


def test_fetch_thinkpool_issue_news_report_snapshot_renders_modules(monkeypatch):
    result = render_thinkpool_issue_news_report_snapshot(monkeypatch)

    assert "수급 분석" in result
    assert "22일 삼성전자," in result
    assert "투신 순매수 상위에 지속적으로 랭킹되고 있는 종목입니다." in result
    assert "3일 누적 기관 순매매 : 1,437,063 백만원" in result
