from __future__ import annotations

from mtd_shared.kr_thinkpool_core import (
    format_thinkpool_issue_news_report_snapshot,
    format_thinkpool_stock_discussion,
    normalize_thinkpool_issue_keywords,
    normalize_thinkpool_modules,
    normalize_thinkpool_summary,
    normalize_thinkpool_upjong,
    parse_thinkpool_discussion_detail,
    parse_thinkpool_discussion_list,
)

LIST_HTML = """
<div class="post">
  <a href="/stockDiscuss/005930/cont/11883831"><span class="obj">[리포트] 삼성전자 <b>BUY</b></span></a>
  <span class="recount">[2]</span>
  <span class="nickname float-start">데이리포트</span>
  <span class="date float-start">09:36</span>
  <span>조회 <em>55</em></span>
  <span>추/반 <em>4/1</em></span>
</div>
</div>
<div class="post"><a href="/stockDiscuss/000660/cont/9"><span class="obj">둘째 글</span></a></div></div>
"""

DETAIL_HTML = """
<div class="viewContent">
  <div>
    <style>@font-face { font-family: hidden; }</style>
    <script>privateCode()</script>
    <p>현대차 실적 본문</p>
  </div>
  <div class="board-top-btn"></div>
</div>
<script>window.__NUXT__={data:[{readData:{regdate:"2026\\/05\\/22 09:36"}}]}</script>
"""


def test_parse_thinkpool_discussion_list() -> None:
    entries = parse_thinkpool_discussion_list(LIST_HTML)
    assert len(entries) == 2
    assert entries[0] == {
        "code": "005930",
        "sn": "11883831",
        "title": "[리포트] 삼성전자 BUY",
        "writer": "데이리포트",
        "date": "09:36",
        "views": "55",
        "recommends": "4",
        "opposes": "1",
        "comments": "2",
    }
    assert entries[1]["code"] == "000660"
    assert entries[1]["writer"] == ""


def test_parse_thinkpool_discussion_detail_strips_styles_and_normalizes_regdate() -> None:
    detail = parse_thinkpool_discussion_detail(
        DETAIL_HTML,
        safe_date=lambda raw: f"safe:{raw}",
    )
    assert detail["content"] == "현대차 실적 본문"
    assert detail["regdate"] == "safe:2026/05/22 09:36"

    default = parse_thinkpool_discussion_detail(DETAIL_HTML)
    assert default["regdate"] == "2026-05-22 09:36"


def test_thinkpool_snapshot_normalizers() -> None:
    upjong = normalize_thinkpool_upjong({"type": " 코스피 ", "ctName": "전기·전자", "header": "IT"})
    assert upjong == {"type": "코스피", "category_name": "전기·전자", "framing": "IT"}
    bold, thin = normalize_thinkpool_summary(
        {
            "boldSummary": {"text": " 요약 "},
            "thinSummaryList": [{"title": "헤드라인"}, {"title": " "}, "bad"],
        }
    )
    assert bold == "요약"
    assert len(thin) == 1
    assert normalize_thinkpool_issue_keywords(
        [{"is_str": "반도체"}, {"is_str": "반도체"}, {"is_str": "HBM"}]
    ) == ["반도체", "HBM"]
    modules = normalize_thinkpool_modules(
        [
            {"module_name": "수급", "module_title": "<b>제목</b>", "module_cnts": "<div>본문</div>", "module_url": "u"},
            {"module_title": "skip", "module_summary": ""},
        ],
        module_limit=1,
        include_links=True,
    )
    assert len(modules) == 1
    assert modules[0]["title"] == "제목"
    assert modules[0]["link"] == "u"


def test_format_thinkpool_snapshot_with_links_and_errors() -> None:
    rendered = format_thinkpool_issue_news_report_snapshot(
        "005930.KS",
        upjong={"type": "코스피", "ctName": "전기·전자", "header": "글로벌 IT기업"},
        summary={
            "boldSummary": {"text": "15개 증권사가 목표가 상향"},
            "thinSummaryList": [
                {"title": "52주 신고가 경신", "wDate": "05/22", "url": "https://example.com/1"}
            ],
        },
        keywords=[{"is_str": "반도체"}, {"is_str": "HBM"}],
        modules=[
            {
                "module_name": "수급 분석",
                "module_title": "22일 삼성전자",
                "module_summary": "요약",
                "module_cnts": "<div>상세</div>",
                "module_date": "05/22 18:45",
                "module_url": "https://example.com/module",
            }
        ],
        errors=["upjong:TimeoutError"],
        item_url="https://www.thinkpool.com/item/005930",
        include_links=True,
    )
    assert "## ThinkPool issue / news / report snapshot for 005930.KS" in rendered
    assert "- Market context: 코스피 / 전기·전자" in rendered
    assert "- Framing: 글로벌 IT기업" in rendered
    assert "- Key issues: 반도체, HBM" in rendered
    assert "- ThinkPool summary: 15개 증권사가 목표가 상향" in rendered
    assert "- Link: https://www.thinkpool.com/item/005930" in rendered
    assert "- Partial fetch warnings: upjong:TimeoutError" in rendered
    assert "### [05/22] 52주 신고가 경신" in rendered
    assert "- Link: https://example.com/1" in rendered
    assert "### 22일 삼성전자" in rendered
    assert "- Module: 수급 분석" in rendered
    assert "- Published: 05/22 18:45" in rendered
    assert "- Link: https://example.com/module" in rendered
    assert "- Summary: 요약" in rendered
    assert "- Detail excerpt: 상세" in rendered


def test_format_thinkpool_snapshot_without_links_and_unavailable() -> None:
    rendered = format_thinkpool_issue_news_report_snapshot(
        "005930.KS",
        summary={"thinSummaryList": [{"title": "헤드라인", "wDate": "05/22"}]},
        modules=[{"module_name": "모듈", "module_date": "d"}],
        include_links=False,
    )
    assert "- [05/22] 헤드라인" in rendered
    assert "### [05/22]" not in rendered
    assert "- Published: d" in rendered
    assert "https://example.com" not in rendered

    empty = format_thinkpool_issue_news_report_snapshot(
        "005930.KS",
        errors=["issues:ValueError"],
    )
    assert empty == "<ThinkPool snapshot unavailable for 005930.KS: issues:ValueError>"
    assert format_thinkpool_issue_news_report_snapshot("005930.KS") == (
        "<ThinkPool snapshot unavailable for 005930.KS: no parsable content>"
    )


def test_format_thinkpool_stock_discussion_uses_aligned_details_and_limit() -> None:
    entries = parse_thinkpool_discussion_list(LIST_HTML)
    rendered = format_thinkpool_stock_discussion(
        "005930.KS",
        entries,
        details=[{"content": "상세 본문", "regdate": "2026-05-23 10:01"}],
        detail_url_template="https://m.thinkpool.com/stockDiscuss/{code}/cont/{sn}",
        limit=1,
    )
    assert "## ThinkPool stock discussion for 005930.KS" in rendered
    assert "### [리포트] 삼성전자 BUY" in rendered
    assert "- Writer: 데이리포트" in rendered
    assert "- Written at: 2026-05-23 10:01" in rendered
    assert "- Views / Recs / Opposes / Comments: 55 / 4 / 1 / 2" in rendered
    assert "- Link: https://m.thinkpool.com/stockDiscuss/005930/cont/11883831" in rendered
    assert "- Content excerpt: 상세 본문" in rendered
    assert "000660" not in rendered
