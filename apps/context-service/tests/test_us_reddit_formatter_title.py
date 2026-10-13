"""Post titles are flattened to a single line before rendering.

Each post occupies one ``  [meta] title`` line (plus an optional excerpt line).
A raw newline inside a Reddit title would split that into two lines and break
the block structure the sentiment prompt reads, so the flattening is load
bearing and is guarded separately from the body-excerpt rules.
"""

from __future__ import annotations

from us_reddit_test_support import render_posts, rss_post


def test_newlines_in_the_title_are_flattened(monkeypatch):
    rendered = render_posts(
        monkeypatch, [rss_post(title=" NVDA\npops on\nguidance ", selftext="")]
    )

    assert "NVDA pops on guidance" in rendered
    # header + exactly one post line, no stray continuation lines
    assert len(rendered.splitlines()) == 2


def test_missing_title_renders_an_empty_label(monkeypatch):
    rendered = render_posts(monkeypatch, [rss_post(title=None, selftext="")])

    assert len(rendered.splitlines()) == 2
