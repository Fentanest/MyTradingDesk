"""A crypto pair (BTC-USD) barely matches Reddit text; search the base."""

from __future__ import annotations

from us_reddit_test_support import atom_response, patch_urlopen

from service.providers.adapters import us_reddit


def test_crypto_pair_is_searched_by_its_base_symbol(monkeypatch):
    urls = patch_urlopen(monkeypatch, atom_response())

    payload = us_reddit.fetch_reddit_posts(
        "BTC-USD", subreddits=("stocks",), inter_request_delay=0, access_mode="rss"
    )

    assert "q=BTC&" in urls[0]
    assert "BTC-USD" not in urls[0]
    assert "mentioning BTC" in payload


def test_compact_crypto_pair_is_searched_by_its_base_symbol(monkeypatch):
    urls = patch_urlopen(monkeypatch, atom_response())

    us_reddit.fetch_reddit_posts("ETHUSDT", subreddits=("stocks",), inter_request_delay=0, access_mode="rss")

    assert "q=ETH&" in urls[0]


def test_equity_ticker_passes_through_untouched(monkeypatch):
    urls = patch_urlopen(monkeypatch, atom_response())

    us_reddit.fetch_reddit_posts("NVDA", subreddits=("stocks",), inter_request_delay=0, access_mode="rss")

    assert "q=NVDA&" in urls[0]


def test_lowercase_ticker_is_still_upper_cased(monkeypatch):
    urls = patch_urlopen(monkeypatch, atom_response())

    payload = us_reddit.fetch_reddit_posts(
        " nvda ", subreddits=("stocks",), inter_request_delay=0, access_mode="rss"
    )

    assert "q=NVDA&" in urls[0]
    assert "mentioning NVDA" in payload
