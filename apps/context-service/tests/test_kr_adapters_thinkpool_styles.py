from service.providers.adapters import kr_thinkpool


def test_discussion_drops_embedded_css_before_truncating(monkeypatch):
    page = '<div class="viewContent"><div><style type="text/css">@font-face {' + 'font-family: hidden;' * 100 + '}</style><script>hidden()</script><p>현대차 실적 본문</p></div><div class="board-top-btn">'
    monkeypatch.setattr(kr_thinkpool, "fetch_text", lambda *a, **kw: page)
    result = kr_thinkpool._fetch_thinkpool_discussion_detail("005380", "11916425")
    assert result["content"] == "현대차 실적 본문"
