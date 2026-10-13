from __future__ import annotations

from us_reddit_test_support import json_post, render_posts, rss_post


def test_rss_posts_omit_missing_metrics_instead_of_printing_fake_zeros(monkeypatch):
    payload = render_posts(monkeypatch, [rss_post()])

    assert "(via RSS feed; scores/comments unavailable):" in payload
    assert "↑" not in payload
    assert "0c" not in payload
    assert "  [2026-05-20] NVDA pops" in payload
    assert "    body excerpt: great quarter" in payload


def test_json_posts_still_render_score_and_comment_counts(monkeypatch):
    payload = render_posts(monkeypatch, [json_post()])

    assert "1234↑" in payload
    assert "56c" in payload
    assert "via RSS" not in payload
    assert "r/stocks — 1 recent posts mentioning NVDA:" in payload


def test_missing_timestamp_renders_the_question_mark_placeholder(monkeypatch):
    payload = render_posts(monkeypatch, [rss_post(created_utc=None)])

    assert "  [?] NVDA pops" in payload
