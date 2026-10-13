"""advanced_market_data must resolve yfinance symbols like the rest of the app.

The module called ``yf.Ticker(ticker.upper())`` directly, so a broker-style
symbol the CLI/web layer accepts (``BTCUSD``, ``XAUUSD``) reached Yahoo
unresolved and returned nothing, while every other yfinance entry point routes
through ``symbol_utils.normalize_symbol``.

Korean tickers must survive that routing byte-for-byte: KRX lookups, cache keys
and market-profile inference all key off the exact string.
"""

import unittest
from unittest import mock

import pytest

from tradingagents.dataflows import advanced_market_data as amd

from .advanced_market_yfinance_test_support import patched_ticker


@pytest.mark.unit
class AdvancedMarketSymbolNormalizationTests(unittest.TestCase):
    def _symbol_used_by(self, call, ticker):
        with patched_ticker(expiries=()) as built:
            call(ticker)
        self.assertTrue(built, "expected the module to construct a yf.Ticker")
        return built[0].symbol

    def test_broker_symbols_resolve_to_yahoo_symbols(self):
        cases = {
            "btcusd": "BTC-USD",
            "XAUUSD": "GC=F",
            "eurusd": "EURUSD=X",
            "spx500": "^GSPC",
        }
        for raw, expected in cases.items():
            with self.subTest(raw=raw):
                self.assertEqual(
                    self._symbol_used_by(amd.get_options_chain_analysis, raw), expected
                )

    def test_plain_equities_are_only_upper_cased(self):
        self.assertEqual(self._symbol_used_by(amd.get_options_chain_analysis, "aapl"), "AAPL")
        self.assertEqual(
            self._symbol_used_by(amd.get_options_chain_analysis, " cnc.to "), "CNC.TO"
        )

    def test_korean_tickers_pass_through_unchanged(self):
        # KR tickers never reach yfinance from the broker-flow / research paths
        # (they branch to the KRX/Naver sources first), but the shared symbol
        # resolver must still be a no-op for them.
        for raw in ("005930", "005930.KS", "068270.KQ", "000660.KS"):
            with self.subTest(raw=raw):
                self.assertEqual(amd._canonical_yf_symbol(raw), raw)
        self.assertEqual(amd._canonical_yf_symbol(" 005930.ks "), "005930.KS")

    def test_korean_tickers_never_reach_yfinance_from_broker_flow(self):
        def _offline(*args, **kwargs):
            raise RuntimeError("no network in tests")

        with patched_ticker() as built:
            with mock.patch.object(amd, "_fetch_text", _offline):
                report = amd.get_institutional_broker_flow("005930.KS")
        self.assertEqual(built, [])
        self.assertIn("unavailable", report)

    def test_resolver_is_fail_open_on_bad_input(self):
        self.assertEqual(amd._canonical_yf_symbol(""), "")
        self.assertEqual(amd._canonical_yf_symbol("   "), "")


if __name__ == "__main__":
    unittest.main()
