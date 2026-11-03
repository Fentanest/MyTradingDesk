"""The default per-subreddit fetch must go straight to RSS.

The JSON search endpoint is WAF-blocked for public clients (upstream #862) and
probing it on every call doubled our per-IP request volume, which is what
tripped 429s on the RSS fallback.
"""

from __future__ import annotations

from service.providers.adapters import us_reddit

from us_reddit_test_support import atom_response, patch_urlopen


def test_default_fetch_uses_rss_and_never_touches_the_json_endpoint(monkeypatch):
    urls = patch_urlopen(monkeypatch, atom_response())

    posts = us_reddit._fetch_subreddit("NVDA", "stocks", 5, 5.0)

    assert len(urls) == 1
    assert "search.rss" in urls[0]
    assert "search.json" not in urls[0]
    assert all(post["source"] == "rss" for post in posts)


def test_one_combined_request_for_all_subreddits(monkeypatch):
    us_reddit._combined_cache.clear()
    urls = patch_urlopen(monkeypatch, atom_response())

    us_reddit.fetch_reddit_posts(
        "NVDA", subreddits=("stocks", "investing"), inter_request_delay=0
    )

    assert len(urls) == 1
    assert "subreddit%3Astocks" in urls[0] and "subreddit%3Ainvesting" in urls[0]


def test_identified_user_agent_replaces_the_browser_spoof(monkeypatch):
    seen: dict[str, str] = {}

    def fake_urlopen(req, timeout=None):
        seen.update(req.headers)
        return atom_response()

    monkeypatch.setattr(us_reddit, "urlopen", fake_urlopen)
    us_reddit._fetch_subreddit_rss("NVDA", "stocks", 5, 5.0)

    user_agent = seen["User-agent"]
    assert user_agent.startswith("mytradingdesk-context-service/")
    assert "Mozilla" not in user_agent
