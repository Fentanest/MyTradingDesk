from __future__ import annotations

from service.providers.adapters import us_reddit

from us_reddit_test_support import atom_response, patch_urlopen


def test_rss_entries_parse_into_posts_without_score_or_comment_counts(monkeypatch):
    urls = patch_urlopen(monkeypatch, atom_response())

    posts = us_reddit._fetch_subreddit_rss("NVDA", "stocks", 5, 5.0)

    assert urls == [
        "https://www.reddit.com/r/stocks/search.rss"
        "?q=NVDA&restrict_sr=on&sort=new&t=week&limit=5"
    ]
    assert [post["title"] for post in posts] == [
        "NVDA earnings beat, stock pops",
        "Is NVDA overvalued?",
    ]
    assert posts[0]["created_utc"] > 0
    assert "datacenter unit" in posts[0]["selftext"]
    assert posts[0]["source"] == "rss"
    # The Atom feed carries neither metric — they must stay absent, not zero.
    assert posts[0]["score"] is None
    assert posts[0]["num_comments"] is None


def test_rss_entry_limit_is_respected(monkeypatch):
    patch_urlopen(monkeypatch, atom_response())

    posts = us_reddit._fetch_subreddit_rss("NVDA", "stocks", 1, 5.0)

    assert len(posts) == 1
