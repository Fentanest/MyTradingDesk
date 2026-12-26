from __future__ import annotations

from mtd_shared.kr_toss_core import (
    anonymous_toss_cookie,
    extract_toss_public_api_comment_results,
    format_toss_deferred_comment_feed,
    format_toss_deferred_metadata,
    format_toss_public_api_comments,
    parse_toss_community_html,
    toss_community_unavailable_message,
    toss_html_matches_ticker,
)


def test_anonymous_toss_cookie_has_three_browser_cookies() -> None:
    cookie = anonymous_toss_cookie()
    parts = dict(part.split("=", 1) for part in cookie.split("; "))
    assert set(parts) == {"deviceId", "XSRF-TOKEN", "_browserId"}
    assert all(parts.values())
    assert anonymous_toss_cookie() != cookie


def test_toss_html_matches_ticker() -> None:
    assert toss_html_matches_ticker('<a href="/stocks/A005930/community">', "005930.KS")
    assert toss_html_matches_ticker("A005930", "005930")
    assert toss_html_matches_ticker("stock genetically 005930", "005930.KS") is False
    assert toss_html_matches_ticker("/stocks/A000660", "005930.KS") is False
    assert toss_html_matches_ticker("anything", "AAPL") is False


def test_parse_toss_community_html_from_json_ld() -> None:
    html_text = """
    <script type="application/ld+json">
    {
      "@type": "QAPage",
      "mainEntity": {
        "suggestedAnswer": [
          {
            "text": "삼성전자 좋아보임\\nHBM 기대감 유지",
            "author": {"name": "토스주주"},
            "dateCreated": "2026-05-22T10:15:00Z",
            "url": "https://www.tossinvest.com/community/posts/123",
            "upvoteCount": 7
          },
          {"text": "second post", "author": {"name": "second"}}
        ]
      }
    }
    </script>
    """
    result = parse_toss_community_html(
        html_text,
        ticker="005930.KS",
        limit=1,
        source_label="env:TEST",
    )
    assert "## Toss Securities community for 005930.KS" in result
    assert "- Source: env:TEST" in result
    assert "### 삼성전자 좋아보임" in result
    assert "- Author: 토스주주" in result
    assert "- Written at: 2026-05-22 10:15" in result
    assert "- Link: https://www.tossinvest.com/community/posts/123" in result
    assert "- Upvotes: 7" in result
    assert "- Content excerpt: 삼성전자 좋아보임\nHBM 기대감 유지" in result
    assert "second post" not in result


def test_parse_toss_community_html_fallback_dom_post() -> None:
    html_text = """
    <a href="/community/posts/77">
      <label class="_174waef6">
        <span>작성자</span><span>배지</span><span>3분</span>
      </label>
      <time datetime="2026-05-23T10:20:30Z"></time>
      <div class="_174waef7">
        <span style="display: block; color: red;">제목 글</span>
        <span class="abc_1yo0nnj0">본문 내용</span>
      </div>
      </div>
      </article>
      <section class="_1xpvgh71"><span>매수</span><span>100주</span></section>
    </a>
    """
    result = parse_toss_community_html(
        html_text,
        ticker="005930.KS",
        limit=5,
        source_label="file:x",
    )
    assert "### 제목 글" in result
    assert "- Author: 작성자" in result
    assert "- Badges: 배지" in result
    assert "- Written at: 2026-05-23 10:20" in result
    assert "- Link: https://tossinvest.com/community/posts/77" in result
    assert "- Content excerpt: 본문 내용" in result
    assert "- Trade context: 매수 | 100주" in result


def test_parse_toss_community_html_returns_empty_without_posts() -> None:
    assert parse_toss_community_html("<html></html>", ticker="005930", limit=3, source_label="x") == ""


def test_extract_and_format_toss_public_api_comments_dedupes_and_formats() -> None:
    payload = {
        "result": {
            "results": [
                {
                    "commentId": 123,
                    "author": {"nickname": "닉"},
                    "message": {"title": "제목", "message": "본문 <b>강조</b>"},
                    "createdAt": "2026-05-23T01:02:03Z",
                    "board": {"topic": ""},
                    "statistic": {"likeCount": 2, "replyCount": 1, "readCount": 9},
                    "execution": {
                        "orderSide": "BUY",
                        "quantity": 3,
                        "averageExecutionPriceKrw": 70000,
                        "executedAt": "2026-05-23T01:00:00Z",
                        "stockName": "삼성전자",
                    },
                    "holding": {"shareHoldingStatus": "보유"},
                },
                {
                    "commentId": 123,
                    "author": {"nickname": "중복"},
                    "message": {"title": "중복 글", "message": "중복"},
                },
                "not-a-dict",
            ]
        }
    }
    results = extract_toss_public_api_comment_results(payload)
    assert len(results) == 2
    assert extract_toss_public_api_comment_results({"result": {"results": "bad"}}) == []
    assert extract_toss_public_api_comment_results(None) == []

    rendered = format_toss_public_api_comments(
        "005930.KS",
        results,
        subject_id="subject-1",
        board_topic="반도체",
        limit=5,
    )
    assert "- Subject ID: subject-1" in rendered
    assert "### 제목" in rendered
    assert "- Author: 닉" in rendered
    assert "- Topic: 반도체" in rendered
    assert "- Written at: 2026-05-23 01:02" in rendered
    assert "- Link: https://www.tossinvest.com/community/posts/123" in rendered
    assert "- Stats: likes=2 | replies=1 | reads=9" in rendered
    assert "- Holding status: 보유" in rendered
    assert "- Content excerpt: 본문 강조" in rendered
    assert "- Trade context: 삼성전자 | BUY | qty=3 | avg=70000 | at=2026-05-23 01:00" in rendered
    assert "중복 글" not in rendered


def test_toss_deferred_and_unavailable_messages() -> None:
    metadata = format_toss_deferred_metadata("005930.KS", company_query=" 삼성전자 ")
    assert "- Source: deferred in full bundle" in metadata
    assert "- Topic: 삼성전자" in metadata
    deferred = format_toss_deferred_comment_feed("005930.KS", subject_id="sid", board_topic="반도체")
    assert "- Subject ID: sid" in deferred
    assert "- Topic: 반도체" in deferred
    unavailable = toss_community_unavailable_message()
    assert unavailable.startswith("## Toss Securities community\nStatus: unavailable")
    assert "TOSSINVEST_COMMUNITY_HTML" in unavailable


def test_format_toss_public_api_comments_handles_empty_title_and_body() -> None:
    rendered = format_toss_public_api_comments(
        "005930.KS",
        [
            {
                "commentId": 456,
                "author": {"nickname": "닉"},
                "message": {"title": "", "message": ""},
            }
        ],
        subject_id="subject-empty",
        board_topic="반도체",
        limit=5,
    )
    assert "### (community post)" in rendered
