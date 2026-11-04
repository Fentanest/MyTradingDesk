from tradingagents.dataflows.korea_sources_thinkpool import _fetch_thinkpool_discussion_detail
from tradingagents.dataflows.korea_sources_shared import truncate_text


def test_discussion_removes_css_and_script_before_excerpt_limit():
    page = '<div class="viewContent"><div><style type="text/css">@font-face {' + 'font-family: hidden;' * 100 + '}</style><script>privateCode()</script><p>현대차 실적 본문</p></div><div class="board-top-btn">'
    result = _fetch_thinkpool_discussion_detail(
        "005380", "11916425", fetch_text=lambda *a, **kw: page,
        truncate_text=truncate_text, safe_date=lambda s: s,
        thinkpool_discussion_detail_url="https://m.thinkpool.com/stockDiscuss/{code}/cont/{sn}",
    )
    assert result["content"] == "현대차 실적 본문"
