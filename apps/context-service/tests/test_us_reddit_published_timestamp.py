"""`_iso_to_timestamp` must fail open on a malformed Atom ``published`` value.

The entry loop calls it *outside* the fetcher's try/except, so an unguarded
``ValueError`` from one bad timestamp escapes ``fetch_reddit_posts`` and breaks
the whole bundle build — the exact fail-open contract this adapter claims.
"""

from __future__ import annotations

from service.providers.adapters.us_reddit import _fetch_subreddit_rss, _iso_to_timestamp

from us_reddit_test_support import bytes_response, patch_urlopen

_ATOM_WITH_BAD_TIMESTAMP = b"""<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
  <entry>
    <title>Broken timestamp entry</title>
    <published>2026-13-45T99:99:99Z</published>
    <content type="html">&lt;p&gt;body&lt;/p&gt;</content>
  </entry>
</feed>
"""


def test_none_and_empty_are_none():
    assert _iso_to_timestamp(None) is None
    assert _iso_to_timestamp("") is None


def test_garbage_is_none_rather_than_raising():
    assert _iso_to_timestamp("not-a-date") is None


def test_out_of_range_components_are_none_rather_than_raising():
    # datetime.fromisoformat raises ValueError("month must be in 1..12") here.
    assert _iso_to_timestamp("2026-13-45T99:99:99Z") is None


def test_valid_zulu_timestamp_parses_to_an_epoch():
    assert _iso_to_timestamp("2026-05-20T14:30:00Z") > 0


def test_a_bad_timestamp_does_not_escape_the_fetcher(monkeypatch):
    patch_urlopen(monkeypatch, bytes_response(_ATOM_WITH_BAD_TIMESTAMP))

    posts = _fetch_subreddit_rss("NVDA", "stocks", 5, 10.0)

    assert len(posts) == 1
    assert posts[0]["title"] == "Broken timestamp entry"
    assert posts[0]["created_utc"] is None
