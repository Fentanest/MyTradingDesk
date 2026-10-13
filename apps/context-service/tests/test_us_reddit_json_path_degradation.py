"""The JSON search path is kept but off the default route (upstream #862).

It still has to degrade cleanly when exercised: per-subreddit JSON -> this
fork's global ``/search.json?q=<ticker> subreddit:<sub>`` stage -> RSS.
"""

from __future__ import annotations

import http.client

from service.providers.adapters import us_reddit

from us_reddit_test_support import (
    atom_response,
    http_error,
    json_response,
    patch_urlopen,
    raising_response,
)


def test_json_403_falls_back_to_global_search_then_to_rss(monkeypatch):
    urls = patch_urlopen(
        monkeypatch, http_error(403), http_error(403), atom_response()
    )

    posts = us_reddit._fetch_subreddit_json("NVDA", "stocks", 5, 5.0)

    assert "https://www.reddit.com/r/stocks/search.json?" in urls[0]
    assert urls[1].startswith("https://www.reddit.com/search.json?")
    assert "subreddit%3Astocks" in urls[1]
    assert "search.rss" in urls[2]
    assert posts and posts[0]["source"] == "rss"


def test_global_search_result_is_used_when_it_succeeds(monkeypatch):
    urls = patch_urlopen(monkeypatch, http_error(403), json_response())

    posts = us_reddit._fetch_subreddit_json("NVDA", "stocks", 5, 5.0)

    assert len(urls) == 2
    assert [post["title"] for post in posts] == ["NVDA earnings beat, stock pops"]
    assert posts[0]["score"] == 1234


def test_chunked_transfer_error_on_json_also_degrades_to_rss(monkeypatch):
    urls = patch_urlopen(
        monkeypatch,
        raising_response(http.client.IncompleteRead(b"")),
        raising_response(http.client.IncompleteRead(b"")),
        atom_response(),
    )

    posts = us_reddit._fetch_subreddit_json("NVDA", "stocks", 5, 5.0)

    assert len(urls) == 3
    assert posts and posts[0]["source"] == "rss"


def test_json_path_requests_raw_json_bodies(monkeypatch):
    urls = patch_urlopen(monkeypatch, json_response())

    us_reddit._fetch_subreddit_json("NVDA", "stocks", 5, 5.0)

    assert "raw_json=1" in urls[0]
