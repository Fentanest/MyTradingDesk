from .korea_sources_community_toss_test_support import render_toss_stock_community_from_env


def test_fetch_toss_stock_community_renders_exported_content(monkeypatch):
    result = render_toss_stock_community_from_env(monkeypatch)

    assert "토스주주" in result
    assert "삼성전자 좋아보임" in result
    assert "HBM 기대감 유지" in result
    assert "https://www.tossinvest.com/community/posts/123" in result
