from .korea_sources_thinkpool_snapshot_test_support import render_thinkpool_issue_news_report_snapshot


def test_fetch_thinkpool_issue_news_report_snapshot_renders_summary(monkeypatch):
    result = render_thinkpool_issue_news_report_snapshot(monkeypatch)

    assert "ThinkPool issue / news / report snapshot for 005930.KS" in result
    assert "코스피 / 코스피 전기·전자" in result
    assert "글로벌 IT기업" in result
    assert "반도체, 삼성그룹, HBM" in result
    assert "15개 증권사가 목표가 상향" in result
    assert "52주 신고가 경신" in result

