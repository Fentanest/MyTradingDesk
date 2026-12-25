"""A 429 from Reddit's per-IP rate limit must cost one honoured backoff, not
a blanked feed and not an unbounded retry loop."""

from __future__ import annotations

from us_reddit_test_support import (
    atom_response,
    http_error,
    patch_urlopen,
    record_sleeps,
)

from service.providers.adapters import us_reddit


def test_429_backs_off_once_then_retries_successfully(monkeypatch):
    slept = record_sleeps(monkeypatch)
    urls = patch_urlopen(monkeypatch, http_error(429), atom_response())

    posts = us_reddit._fetch_subreddit_rss("NVDA", "stocks", 5, 5.0)

    assert len(urls) == 2  # original + exactly one retry
    assert slept == [5.0]  # default backoff when no Retry-After is sent
    assert len(posts) == 2


def test_retry_after_header_is_honoured(monkeypatch):
    slept = record_sleeps(monkeypatch)
    patch_urlopen(monkeypatch, http_error(429, retry_after="12"), atom_response())

    us_reddit._fetch_subreddit_rss("NVDA", "stocks", 5, 5.0)

    assert slept == [12.0]


def test_absurd_retry_after_is_capped(monkeypatch):
    slept = record_sleeps(monkeypatch)
    patch_urlopen(monkeypatch, http_error(429, retry_after="600"), atom_response())

    us_reddit._fetch_subreddit_rss("NVDA", "stocks", 5, 5.0)

    assert slept == [30.0]


def test_garbage_retry_after_falls_back_to_the_default_backoff(monkeypatch):
    slept = record_sleeps(monkeypatch)
    patch_urlopen(monkeypatch, http_error(429, retry_after="soon"), atom_response())

    us_reddit._fetch_subreddit_rss("NVDA", "stocks", 5, 5.0)

    assert slept == [5.0]


def test_retry_after_zero_is_honoured_not_treated_as_absent(monkeypatch):
    slept = record_sleeps(monkeypatch)
    patch_urlopen(monkeypatch, http_error(429, retry_after="0"), atom_response())

    assert us_reddit._retry_after_seconds(http_error(429, retry_after="0")) == 0.0
    us_reddit._fetch_subreddit_rss("NVDA", "stocks", 5, 5.0)

    assert slept == [0.0]


def test_second_429_gives_up_cleanly_without_a_third_request(monkeypatch):
    record_sleeps(monkeypatch)
    urls = patch_urlopen(monkeypatch, http_error(429))

    posts = us_reddit._fetch_subreddit_rss("NVDA", "stocks", 5, 5.0)

    assert len(urls) == 2
    assert posts == []


def test_non_429_http_error_is_not_retried(monkeypatch):
    slept = record_sleeps(monkeypatch)
    urls = patch_urlopen(monkeypatch, http_error(403))

    posts = us_reddit._fetch_subreddit_rss("NVDA", "stocks", 5, 5.0)

    assert len(urls) == 1
    assert slept == []
    assert posts == []
