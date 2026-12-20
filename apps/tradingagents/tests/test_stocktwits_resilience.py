"""StockTwits fetch: transport-error resilience (#1024) and crypto symbol
mapping (#1113).

StockTwits lists crypto under ``<BASE>.X`` (Yahoo's ``BTC-USD`` 404s), and any
transport error must degrade to a placeholder rather than raise.
"""

from __future__ import annotations

import http.client
import json
from unittest.mock import patch
from urllib.error import HTTPError

import pytest

from tradingagents.dataflows import stocktwits


def _no_curl_cffi():
    """Disable this fork's curl_cffi first-stage fetcher.

    Upstream calls ``urlopen`` directly; the KR fork tries curl_cffi first
    (Cloudflare) and only then urllib, so patching ``urlopen`` alone would let
    the test hit the real network.
    """
    return patch.object(
        stocktwits,
        "_fetch_payload_via_curl_cffi",
        side_effect=RuntimeError("curl_cffi disabled for test"),
    )


def _raise(exc):
    class _Resp:
        def __enter__(self_inner):
            return self_inner

        def __exit__(self_inner, *a):
            return False

        def read(self_inner):
            raise exc
    return _Resp()


@pytest.mark.unit
class TestStockTwitsResilience:
    @pytest.mark.parametrize(
        "exc",
        [
            http.client.IncompleteRead(b""),
            HTTPError("url", 503, "down", {}, None),
            TimeoutError("slow"),
        ],
    )
    def test_transport_errors_return_placeholder(self, exc):
        with _no_curl_cffi(), patch.object(
            stocktwits, "urlopen", return_value=_raise(exc)
        ):
            out = stocktwits.fetch_stocktwits_messages("NVDA")
        assert "unavailable" in out.lower()
        assert out.startswith("<stocktwits unavailable")


@pytest.mark.unit
class TestStockTwitsCryptoSymbols:
    @pytest.mark.parametrize(
        ("ticker", "expected"),
        [
            ("BTC-USD", "BTC.X"),
            ("eth-usd", "ETH.X"),
            ("SOL-USD", "SOL.X"),
            ("BTCUSD", "BTC.X"),      # undashed broker form
            ("BTC-USDT", "BTC.X"),    # stablecoin quote
            ("AMD", "AMD"),
            ("BRK-B", "BRK-B"),       # dashed class share: untouched
            ("GOLD", "GOLD"),         # real equity (aliases elsewhere): untouched here
            ("XYZ-USD", "XYZ-USD"),   # unknown base: not treated as crypto
        ],
    )
    def test_symbol_mapping(self, ticker, expected):
        assert stocktwits._stocktwits_symbol(ticker) == expected

    def test_crypto_pair_requests_dot_x_endpoint(self):
        seen = {}

        def fake_urlopen(req, timeout=None):
            seen["url"] = req.full_url
            raise TimeoutError("stop after capturing the URL")

        with _no_curl_cffi(), patch.object(
            stocktwits, "urlopen", side_effect=fake_urlopen
        ):
            stocktwits.fetch_stocktwits_messages("BTC-USD")
        assert "/symbol/BTC.X.json" in seen["url"]


def _stream(body):
    class _Resp:
        def __enter__(self):
            return self

        def __exit__(self, *a):
            return False

        def read(self):
            return json.dumps({"messages": [
                {"created_at": "2026-09-22T10:00:00Z", "body": body,
                 "user": {"username": "u"}, "entities": {}},
            ]}).encode()
    return _Resp()


@pytest.mark.unit
def test_html_entities_in_message_bodies_are_decoded():
    with _no_curl_cffi(), patch.object(stocktwits, "urlopen", return_value=_stream("S&amp;P wasn&#39;t up")):
        out = stocktwits.fetch_stocktwits_messages("NVDA")
    assert "S&P wasn't up" in out
