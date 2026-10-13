"""Tests for accepted futures and forex ticker path-component formats."""

import unittest

import pytest

from tradingagents.dataflows.utils import safe_ticker_component


@pytest.mark.unit
class TestSafeTickerComponentFuturesForexFormats(unittest.TestCase):
    def test_accepts_futures_and_forex_formats(self):
        # Futures use '=' (GC=F gold, CL=F crude), forex/CFD symbols use '+'.
        for ticker in ("GC=F", "CL=F", "ES=F", "XAUUSD+", "EURUSD+"):
            self.assertEqual(safe_ticker_component(ticker), ticker)


if __name__ == "__main__":
    unittest.main()
