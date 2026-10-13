from .korea_sources_naver_company_news_test_support import render_naver_finance_company_news


def test_fetch_naver_finance_company_news_uses_mobile_article_body(monkeypatch):
    result = render_naver_finance_company_news(monkeypatch)

    assert "HBM 공급 확대 기대감으로 강세" in result
