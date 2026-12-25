from __future__ import annotations

import json

from mtd_shared.kr_naver_core import (
    extract_naver_discussion_api_posts,
    extract_naver_finance_article_body,
    find_naver_discussion_payload,
    format_naver_company_news,
    naver_discussion_api_headers,
    naver_discussion_api_params,
    next_naver_discussion_offset,
    parse_naver_discussion_legacy_detail,
    parse_naver_discussion_legacy_list,
    parse_naver_finance_company_news_api,
    parse_naver_finance_company_news_html,
    render_naver_discussion_legacy_posts,
    render_naver_stock_discussion_posts,
)


def test_find_naver_discussion_payload_nested() -> None:
    target = {
        "title": "t",
        "writtenAt": "2026-05-23T01:02:03Z",
        "writer": {"nickname": "n"},
        "contentJsonSwReplaced": "[]",
    }
    assert find_naver_discussion_payload({"a": [{"b": target}]}) is target
    assert find_naver_discussion_payload({"a": 1}) is None


def test_naver_discussion_headers_and_params() -> None:
    assert naver_discussion_api_headers("005930") == {
        "Accept": "application/json, text/plain, */*",
        "Referer": "https://stock.naver.com/domestic/stock/005930/discussion?chip=all",
    }
    params = naver_discussion_api_params("005930", page_size=10)
    assert params["itemCode"] == "005930"
    assert params["discussionType"] == "domesticStock"
    assert params["isCleanbotPassedOnly"] == "false"
    assert params["pageSize"] == "10"
    assert "lastOffset" not in params
    assert naver_discussion_api_params("005930", page_size=5, last_offset="-9")["lastOffset"] == "-9"


def test_extract_naver_discussion_api_posts_filters_and_dedupes() -> None:
    payload = {
        "posts": [
            {"id": "2", "itemCode": "005930", "title": "keep"},
            {"id": "3", "itemCode": "000660", "title": "other"},
            {"id": "2", "itemCode": "005930", "title": "dup"},
            {"id": "4", "itemCode": "005930", "title": "keep2"},
        ]
    }
    seen: set[str] = set()
    posts = extract_naver_discussion_api_posts(
        payload,
        stock_code="005930",
        seen_ids=seen,
        limit=1,
    )
    assert [post["id"] for post in posts] == ["2"]
    assert seen == {"2"}
    assert extract_naver_discussion_api_posts({"posts": []}, stock_code="005930") == []
    assert next_naver_discussion_offset({"lastOffset": "-2"}, None) == "-2"
    assert next_naver_discussion_offset({"lastOffset": "-2"}, "-2") is None
    assert next_naver_discussion_offset({"lastOffset": ""}, None) is None


def test_render_naver_stock_discussion_posts() -> None:
    posts = [
        {
            "id": "101",
            "itemCode": "005930",
            "title": "테스트 글",
            "writtenAt": "2026-05-23T01:02:03Z",
            "writer": {"nickname": "작성자"},
            "contentJsonSwReplaced": '[{"value":"본문 요약"}]',
        },
        {
            "id": "102",
            "itemCode": "005930",
            "title": "다른 글",
            "writer": None,
            "contentSwReplacedButImg": "이미지 대체 본문",
        },
    ]
    rendered = render_naver_stock_discussion_posts("005930.KS", posts)
    assert "## Naver stock discussion for 005930.KS" in rendered
    assert "### 테스트 글" in rendered
    assert "- Writer: 작성자" in rendered
    assert "- Written at: 2026-05-23 01:02" in rendered
    assert "- Link: https://stock.naver.com/domestic/stock/005930/discussion/101" in rendered
    assert "- Content excerpt: 본문 요약" in rendered
    assert "### 다른 글" in rendered
    assert "- Writer: ?" in rendered
    assert "- Content excerpt: 이미지 대체 본문" in rendered


LEGACY_LIST_HTML = """
<a href="/item/board_read.naver?code=005930&nid=11&page=1">first</a>
<a href="/item/board_read.naver?code=005930&nid=11&page=1">dup</a>
<a href="/item/board_read.naver?code=005930&nid=22&page=1">second</a>
"""

LEGACY_DETAIL_HTML = """
<script id="__NEXT_DATA__" type="application/json">
{"props": {"discussion": {"title": "레거시 글", "writtenAt": "2026-05-22T09:30:00Z",
 "writer": {"nickname": "노맥"}, "contentJsonSwReplaced": "[{\\"value\\":\\"레거시 본문\\"}]"}}}
</script>
"""


def test_legacy_discussion_parser_and_renderer() -> None:
    assert parse_naver_discussion_legacy_list(LEGACY_LIST_HTML, stock_code="005930") == ["11", "22"]
    detail = parse_naver_discussion_legacy_detail(LEGACY_DETAIL_HTML)
    assert detail == {
        "title": "레거시 글",
        "writer": "노맥",
        "written_at": "2026-05-22 09:30",
        "content": "레거시 본문",
    }
    assert parse_naver_discussion_legacy_detail("<html></html>") is None

    rendered = render_naver_discussion_legacy_posts(
        "005930.KS",
        "005930",
        [("11", detail)],
        board_read_url="https://finance.naver.com/item/board_read.naver",
        limit=5,
    )
    assert "### 레거시 글" in rendered
    assert "- Writer: 노맥" in rendered
    assert "- Written at: 2026-05-22 09:30" in rendered
    assert "- Link: https://finance.naver.com/item/board_read.naver?code=005930&nid=11&page=1" in rendered
    assert "- Content excerpt: 레거시 본문" in rendered

    empty = render_naver_discussion_legacy_posts(
        "005930.KS",
        "005930",
        [],
        board_read_url="https://finance.naver.com/item/board_read.naver",
    )
    assert empty == "<no detailed Naver discussion posts could be parsed for 005930.KS>"


def test_naver_finance_company_news_html_parser_body_and_formatter() -> None:
    iframe = """
    <td class="title">
      <a href="/item/news_read.naver?office_id=001&article_id=0012345678">삼성전자, HBM 공급 확대 기대</a>
    </td>
    <td class="info">연합뉴스</td>
    <td class="date">2026.05.22 08:15</td>
    """
    entries = parse_naver_finance_company_news_html(iframe)
    assert entries == [
        {
            "title": "삼성전자, HBM 공급 확대 기대",
            "office": "연합뉴스",
            "published": "2026.05.22 08:15",
            "link": "https://n.news.naver.com/mnews/article/001/0012345678",
        }
    ]
    article = '<article id="dic_area">  <b>본문</b> &amp; 요약 </article>'
    assert extract_naver_finance_article_body(article) == "본문 & 요약"
    assert extract_naver_finance_article_body("<html></html>") is None

    formatted = format_naver_company_news(
        "005930.KS",
        [{**entries[0], "body": "본문 요약"}],
        body_limit=1,
    )
    assert "## Korean domestic media coverage for 005930.KS" in formatted
    assert "### 삼성전자, HBM 공급 확대 기대" in formatted
    assert "- Source: 연합뉴스" in formatted
    assert "- Published: 2026.05.22 08:15" in formatted
    assert "- Link: https://n.news.naver.com/mnews/article/001/0012345678" in formatted
    assert "- Body excerpt: 본문 요약" in formatted
    assert format_naver_company_news("005930.KS", []) == ""


def test_naver_finance_company_news_api_parser() -> None:
    payload = {
        "clusters": [
            {
                "items": [
                    {
                        "title": "삼성전자 뉴스",
                        "officeId": "001",
                        "articleId": "0012345678",
                        "datetime": "202605220815",
                        "officeName": "연합뉴스",
                        "body": "본문",
                    }
                ]
            },
            {"items": [{"title": "invalid", "officeId": "x", "articleId": "1"}]},
            {"items": []},
        ]
    }
    entries = parse_naver_finance_company_news_api(payload, limit=8)
    assert entries == [
        {
            "title": "삼성전자 뉴스",
            "office": "연합뉴스",
            "published": "2026-05-22 08:15",
            "link": "https://n.news.naver.com/mnews/article/001/0012345678",
            "body": "본문",
        }
    ]
    assert parse_naver_finance_company_news_api(None) == []
    encoded = json.dumps(payload, ensure_ascii=False)
    assert "삼성전자 뉴스" in encoded
