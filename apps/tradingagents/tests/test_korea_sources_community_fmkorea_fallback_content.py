from .korea_sources_community_fmkorea_test_support import render_fmkorea_stock_board_with_dcinside_fallback


def test_fetch_fmkorea_stock_board_renders_dcinside_fallback_content(monkeypatch):
    result = render_fmkorea_stock_board_with_dcinside_fallback(monkeypatch)

    assert "현대차 현대모비스 다복구해라 ㅅㅂ" in result
    assert "병신 노조때매 현대만쳐맞냐" in result
