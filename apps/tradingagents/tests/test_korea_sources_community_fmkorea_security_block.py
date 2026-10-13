from .korea_sources_community_fmkorea_test_support import render_fmkorea_stock_board_with_dcinside_fallback


def test_fetch_fmkorea_stock_board_reports_security_block_and_fallback(monkeypatch):
    result = render_fmkorea_stock_board_with_dcinside_fallback(monkeypatch)

    assert "FMKorea stock board unavailable" in result
    assert "HTTP 430" in result
    assert "Retry-After 300s" in result
    assert "DCInside krstock fallback" in result

