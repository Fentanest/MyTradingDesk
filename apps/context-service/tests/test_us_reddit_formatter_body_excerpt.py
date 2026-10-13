from __future__ import annotations

from us_reddit_test_support import render_posts, rss_post


def test_body_excerpt_is_truncated_at_240_characters(monkeypatch):
    payload = render_posts(monkeypatch, [rss_post(selftext="x" * 500)])

    assert "    body excerpt: " + "x" * 240 + "…" in payload
    assert "x" * 241 not in payload


def test_newlines_in_the_body_are_flattened(monkeypatch):
    payload = render_posts(monkeypatch, [rss_post(selftext=" first\nsecond ")])

    assert "    body excerpt: first second" in payload


def test_empty_body_drops_the_excerpt_line(monkeypatch):
    payload = render_posts(monkeypatch, [rss_post(selftext="")])

    assert "body excerpt" not in payload
    assert "NVDA pops" in payload
