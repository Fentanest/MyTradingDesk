from .korea_sources_thinkpool_discussion_test_support import render_thinkpool_stock_discussion


def test_fetch_thinkpool_stock_discussion_renders_detail_content(monkeypatch):
    result = render_thinkpool_stock_discussion(monkeypatch)

    assert "NH투자증권에서 22일 삼성전자(005930)에 대해" in result
    assert "목표주가의 추이를 살펴보면 최근 3회 이상 지속적으로 상향조정되고 있다." in result
    assert "https://m.thinkpool.com/stockDiscuss/005930/cont/11883831" in result
