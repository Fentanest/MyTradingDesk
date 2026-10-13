from .korea_sources_community_toss_test_support import render_toss_stock_community_from_env


def test_fetch_toss_stock_community_uses_env_html_export(monkeypatch):
    result = render_toss_stock_community_from_env(monkeypatch)

    assert "Toss Securities community for 005930.KS" in result
    assert "env:TOSSINVEST_COMMUNITY_HTML" in result

