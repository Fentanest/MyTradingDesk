"""``tradingagents.tickers`` (web runtime) must normalize like the CLI does.

Regression: the web runtime's ``normalize_ticker_symbol`` only did
``strip().upper()`` while the CLI delegated to
``dataflows.symbol_utils.normalize_symbol``, so the same user input entered a
run as ``BTCUSD`` on the web and ``BTC-USD`` on the CLI — different symbols,
different data path, different cache keys.
"""

import unittest
from unittest import mock

import pytest

from cli.utils import normalize_ticker_symbol as cli_normalize
from tradingagents.tickers import is_crypto_ticker, normalize_ticker_symbol


@pytest.mark.unit
class TickerNormalizationParityTests(unittest.TestCase):
    def test_matches_cli_for_broker_style_symbols(self):
        for raw in ("BTCUSD", "btcusd", "BTC-USDT", "XAUUSD", "XAUUSD+", "EURUSD", "SPX500"):
            with self.subTest(raw=raw):
                self.assertEqual(normalize_ticker_symbol(raw), cli_normalize(raw))

    def test_canonicalizes_crypto_and_metals(self):
        self.assertEqual(normalize_ticker_symbol("BTCUSD"), "BTC-USD")
        self.assertEqual(normalize_ticker_symbol(" xauusd "), "GC=F")
        self.assertEqual(normalize_ticker_symbol("eurusd"), "EURUSD=X")

    def test_korean_tickers_are_untouched(self):
        # The KR fork keys caches, KRX lookups and market-profile inference off
        # these exact strings — normalization must never rewrite them.
        for raw in ("005930", "005930.KS", "005930.KQ", "068270.KQ", "000660"):
            with self.subTest(raw=raw):
                self.assertEqual(normalize_ticker_symbol(raw), raw)
        self.assertEqual(normalize_ticker_symbol(" 005930.ks "), "005930.KS")

    def test_plain_equities_and_suffixes_are_untouched(self):
        self.assertEqual(normalize_ticker_symbol(" aapl "), "AAPL")
        self.assertEqual(normalize_ticker_symbol("cnc.to"), "CNC.TO")
        self.assertEqual(normalize_ticker_symbol("7203.T"), "7203.T")
        self.assertEqual(normalize_ticker_symbol("^GSPC"), "^GSPC")

    def test_empty_input_still_returns_empty_string(self):
        self.assertEqual(normalize_ticker_symbol(""), "")
        self.assertEqual(normalize_ticker_symbol("   "), "")
        self.assertEqual(normalize_ticker_symbol(None), "")

    def test_falls_back_to_upper_case_when_data_layer_import_fails(self):
        import builtins

        real_import = builtins.__import__

        def _explode(name, *args, **kwargs):
            if name == "tradingagents.dataflows.symbol_utils":
                raise ImportError("simulated missing vendor dependency")
            return real_import(name, *args, **kwargs)

        with mock.patch.object(builtins, "__import__", _explode):
            self.assertEqual(normalize_ticker_symbol(" btcusd "), "BTCUSD")
            self.assertEqual(normalize_ticker_symbol(" 005930.ks "), "005930.KS")


@pytest.mark.unit
class CryptoDetectionParityTests(unittest.TestCase):
    def test_broker_style_crypto_is_detected(self):
        for raw in ("BTCUSD", "btc-usdt", "ETHUSD", "SOL-USD"):
            with self.subTest(raw=raw):
                self.assertTrue(is_crypto_ticker(raw))

    def test_korean_and_us_equities_are_not_crypto(self):
        for raw in ("005930", "005930.KS", "068270.KQ", "AAPL", "GC=F", "EURUSD"):
            with self.subTest(raw=raw):
                self.assertFalse(is_crypto_ticker(raw))

    def test_detect_asset_type_agrees_with_the_cli(self):
        from cli.utils import detect_asset_type as cli_detect
        from tradingagents.web.runtime_model import detect_asset_type

        for raw in ("BTCUSD", "BTC-USD", "AAPL", "005930.KS"):
            with self.subTest(raw=raw):
                self.assertEqual(detect_asset_type(raw), cli_detect(raw).value)


if __name__ == "__main__":
    unittest.main()
