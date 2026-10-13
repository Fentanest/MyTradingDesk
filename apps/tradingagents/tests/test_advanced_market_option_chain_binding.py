"""The option-chain retry lambda must bind its loop variable (ruff B023).

``yf_retry(lambda: ticker_obj.option_chain(expiry))`` closes over the loop
variable by reference. It happens to work only because ``yf_retry`` invokes the
callable immediately; the moment the retry helper defers, retries after the
loop advances, or is wrapped by anything that re-invokes the thunk, every
expiry collapses onto the last one. Bind it with a default argument instead.
"""

import unittest
from unittest import mock

import pytest

from tradingagents.dataflows import advanced_market_data as amd

from .advanced_market_yfinance_test_support import patched_ticker


_EXPIRIES = ("2026-08-21", "2026-09-18")


@pytest.mark.unit
class OptionChainClosureBindingTests(unittest.TestCase):
    def _run_capturing_thunks(self):
        captured = []

        def _recording_retry(func, *args, **kwargs):
            captured.append(func)
            return func()

        with patched_ticker(expiries=_EXPIRIES) as built:
            with mock.patch.object(amd, "yf_retry", _recording_retry):
                report = amd.get_options_chain_analysis("AAPL", expiries_limit=2)
        return report, built[0], captured

    def test_each_expiry_is_requested_once(self):
        report, ticker, _ = self._run_capturing_thunks()
        self.assertEqual(ticker.chain_requests, list(_EXPIRIES))
        for expiry in _EXPIRIES:
            self.assertIn(f"### Expiry {expiry}", report)

    def test_replaying_the_thunks_requests_the_same_expiries(self):
        # With a late-bound closure every replayed thunk asks for the LAST
        # expiry; with a default-bound one each keeps its own.
        _, ticker, captured = self._run_capturing_thunks()
        first_pass = list(ticker.chain_requests)
        ticker.chain_requests.clear()

        for thunk in captured:
            thunk()

        self.assertEqual(ticker.chain_requests, first_pass)
        self.assertEqual(len(set(ticker.chain_requests)), len(_EXPIRIES))

    def test_expiry_specific_data_is_not_duplicated(self):
        # The fake returns a distinct strike per expiry, so a mis-bound closure
        # would print the same strike under both headings.
        report, _, _ = self._run_capturing_thunks()
        self.assertIn("strike=100.0", report)
        self.assertIn("strike=101.0", report)


if __name__ == "__main__":
    unittest.main()
