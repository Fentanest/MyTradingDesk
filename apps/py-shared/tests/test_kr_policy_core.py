from __future__ import annotations

from mtd_shared.kr_policy_core import (
    format_bok_ecos_key_statistics,
    format_bok_monetary_policy_updates,
    format_korean_policy_feeds,
    format_ministry_press_releases,
    parse_bok_ecos_statistics,
    parse_bok_monetary_policy_items,
    parse_ministry_rss_items,
)

RSS_XML = """
<rss><channel>
  <item>
    <title>첫 번째 보도자료</title>
    <pubDate>Fri, 22 May 2026 08:00:00 +0900</pubDate>
    <author>기획재정부</author>
    <link>https://example.com/1</link>
  </item>
  <item><title>두 번째 보도자료</title></item>
</channel></rss>
"""

BOK_HTML = """
<a href='/portal/bbs/B0000169/view.do?nttId=1&amp;menuNo=2' class="i-goView"><b>금통위 기준금리 결정</b></a>
<a href='/portal/bbs/B0000169/view.do?nttId=1&amp;menuNo=2' class="i-goView"><b>금통위 기준금리 결정</b></a>
<a href='/portal/bbs/B0000169/view.do?nttId=2' class="i-goView">  두 번째  </a>
"""

ECOS_PAYLOAD = {
    "KeyStatisticList": {
        "row": [
            {
                "CLASS_NAME": "금리",
                "KEYSTAT_NAME": "기준금리",
                "DATA_VALUE": "2.5",
                "UNIT_NAME": "%",
                "CYCLE": "월",
            }
        ]
    }
}


def test_parse_ministry_rss_items_and_format() -> None:
    items = parse_ministry_rss_items(RSS_XML)
    assert items == [
        {
            "title": "첫 번째 보도자료",
            "published": "Fri, 22 May 2026 08:00:00 +0900",
            "author": "기획재정부",
            "link": "https://example.com/1",
        },
        {
            "title": "두 번째 보도자료",
            "published": "?",
            "author": "?",
            "link": "",
        },
    ]
    assert parse_ministry_rss_items(RSS_XML, limit=1) == items[:1]

    mofe = format_ministry_press_releases(items, ministry="MOFE", limit=1)
    assert "## Ministry of Economy and Finance official feed" in mofe
    assert "### 첫 번째 보도자료" in mofe
    assert "- Published: Fri, 22 May 2026 08:00:00 +0900" in mofe
    assert "- Author: 기획재정부" in mofe
    assert "- Link: https://example.com/1" in mofe
    assert "두 번째" not in mofe

    motie = format_ministry_press_releases(items, ministry="MOTIE")
    assert "## Ministry of Trade, Industry and Energy official feed" in motie
    assert format_ministry_press_releases([], ministry="MOFE") == (
        "<MOFE official feed returned no items>"
    )


def test_parse_and_format_bok_monetary_policy() -> None:
    items = parse_bok_monetary_policy_items(BOK_HTML)
    assert [item["title"] for item in items] == ["금통위 기준금리 결정", "두 번째"]
    assert items[0]["link"] == "https://www.bok.or.kr/portal/bbs/B0000169/view.do?nttId=1&menuNo=2"
    formatted = format_bok_monetary_policy_updates(items, limit=1)
    assert "## Bank of Korea official monetary-policy feed" in formatted
    assert "### 금통위 기준금리 결정" in formatted
    assert "- Link: https://www.bok.or.kr/portal/bbs/B0000169/view.do?nttId=1&menuNo=2" in formatted
    assert "두 번째" not in formatted
    assert format_bok_monetary_policy_updates([]) == (
        "<Bank of Korea official feed returned no parsed items>"
    )


def test_parse_and_format_bok_ecos() -> None:
    rows = parse_bok_ecos_statistics(ECOS_PAYLOAD)
    assert len(rows) == 1
    assert parse_bok_ecos_statistics(ECOS_PAYLOAD, limit=0) == []
    assert parse_bok_ecos_statistics(None) == []
    rendered = format_bok_ecos_key_statistics(rows)
    assert "## Bank of Korea ECOS key statistics" in rendered
    assert "- 금리 | 기준금리: 2.5 % (cycle: 월)" in rendered
    assert format_bok_ecos_key_statistics([]) == "<BOK ECOS returned no key statistics>"


def test_format_korean_policy_feeds_filters_empty_and_strips() -> None:
    rendered = format_korean_policy_feeds([" ## BOK ", "", "   ", "## MOFE"])
    assert rendered == "## BOK\n\n## MOFE"
    assert format_korean_policy_feeds([]) == ""
