from .korea_sources_naver_company_news_test_support import render_naver_finance_company_news


def test_fetch_naver_finance_company_news_renders_headline_metadata(monkeypatch):
    result = render_naver_finance_company_news(monkeypatch)

    assert "Korean domestic media coverage for 005930.KS" in result
    assert "삼성전자, HBM 공급 확대 기대" in result
    assert "연합뉴스" in result
    assert "2026.05.22 08:15" in result
    assert "https://n.news.naver.com/mnews/article/001/0012345678" in result

