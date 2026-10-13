"""Transport failures must fail open.

``IncompleteRead`` / ``BadStatusLine`` come from ``http.client`` and are not
OSErrors, so they used to escape the fetcher and crash the bundle build
(upstream #1024). Malformed XML must degrade the same way.
"""

from __future__ import annotations

import http.client
import xml.etree.ElementTree as ET
from urllib.error import URLError

import pytest

from service.providers.adapters import us_reddit

from us_reddit_test_support import (
    bytes_response,
    patch_urlopen,
    raising_response,
    record_sleeps,
)


@pytest.mark.parametrize(
    "failure",
    [
        raising_response(http.client.IncompleteRead(b"")),
        raising_response(http.client.BadStatusLine("")),
        URLError("connection refused"),
        TimeoutError("timed out"),
        ConnectionResetError("reset by peer"),
        bytes_response(b"<<not xml>>"),
    ],
    ids=["incomplete-read", "bad-status-line", "url-error", "timeout", "reset", "bad-xml"],
)
def test_transport_and_parse_failures_degrade_to_an_empty_result(monkeypatch, failure):
    patch_urlopen(monkeypatch, failure)

    assert us_reddit._fetch_subreddit_rss("NVDA", "stocks", 5, 5.0) == []


def test_parse_error_is_the_failure_mode_for_malformed_xml():
    with pytest.raises(ET.ParseError):
        ET.fromstring(b"<<not xml>>")


def test_total_failure_yields_the_placeholder_block_not_an_exception(monkeypatch):
    record_sleeps(monkeypatch)
    patch_urlopen(monkeypatch, URLError("connection refused"))

    payload = us_reddit.fetch_reddit_posts("NVDA", inter_request_delay=0)

    assert payload == (
        "<no Reddit posts found mentioning NVDA across "
        "r/wallstreetbets, r/stocks, r/investing in the past 7 days>"
    )


def test_partial_failure_keeps_the_per_subreddit_placeholder_line(monkeypatch):
    record_sleeps(monkeypatch)
    monkeypatch.setattr(
        us_reddit,
        "_fetch_subreddit",
        lambda ticker, sub, limit, timeout: [] if sub == "stocks" else [
            {
                "title": "NVDA pops",
                "score": None,
                "num_comments": None,
                "created_utc": None,
                "selftext": "",
                "source": "rss",
            }
        ],
    )

    payload = us_reddit.fetch_reddit_posts(
        "NVDA", subreddits=("stocks", "investing"), inter_request_delay=0
    )

    assert "r/stocks: <no posts found mentioning NVDA in the past 7 days>" in payload
    assert "r/investing — 1 recent posts mentioning NVDA" in payload
