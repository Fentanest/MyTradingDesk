from __future__ import annotations

import pytest

from service.providers.adapters import us_stocktwits

from us_stocktwits_transport_support import capture_request_urls


@pytest.mark.parametrize(
    ("ticker", "expected_symbol"),
    [
        ("BTC-USD", "BTC.X"),
        ("btcusd", "BTC.X"),
        ("ETH-USDT", "ETH.X"),
    ],
)
def test_crypto_pairs_request_the_dot_x_endpoint(monkeypatch, ticker, expected_symbol):
    urls = capture_request_urls(monkeypatch)

    us_stocktwits.fetch_stocktwits_messages(ticker)

    assert urls == [
        f"https://api.stocktwits.com/api/2/streams/symbol/{expected_symbol}.json"
    ]


@pytest.mark.parametrize("ticker", ["AMD", "BRK-B", "GOLD"])
def test_equity_tickers_keep_their_plain_endpoint(monkeypatch, ticker):
    urls = capture_request_urls(monkeypatch)

    us_stocktwits.fetch_stocktwits_messages(ticker)

    assert urls == [f"https://api.stocktwits.com/api/2/streams/symbol/{ticker}.json"]
