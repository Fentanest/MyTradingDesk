"""The checkpoint run signature must key on the market-profile track.

Regression: ``_run_signature`` keyed only analysts/debate/risk/asset, so a
resume of the same ticker+date after flipping ``market_profile`` in config
silently inherited the other track's checkpoint (KR reports resumed into a US
run and vice versa).
"""

import unittest

import pytest

from .run_signature_test_support import bare_trading_graph as _bare_graph


@pytest.mark.unit
class RunSignatureMarketProfileTests(unittest.TestCase):
    def test_market_profile_changes_signature(self):
        kr = _bare_graph(market_profile="kr")._run_signature("stock")
        us = _bare_graph(market_profile="us")._run_signature("stock")
        self.assertNotEqual(kr, us)

    def test_market_profile_is_stable_for_same_track(self):
        first = _bare_graph(market_profile="kr")._run_signature("stock")
        second = _bare_graph(market_profile="kr")._run_signature("stock")
        self.assertEqual(first, second)

    def test_missing_market_profile_attribute_falls_back(self):
        # tests/test_checkpoint_resume.py builds the instance without ever
        # assigning market_profile; the helper must not raise AttributeError.
        graph = _bare_graph()
        self.assertNotIn("market_profile", vars(graph))
        self.assertIn("profile=", graph._run_signature("stock"))

    def test_none_and_empty_profile_are_the_same_signature(self):
        # infer_market_profile may leave the attribute unset/None before the
        # first propagate(); both must land on the legacy (empty) track rather
        # than on two different ones.
        self.assertEqual(
            _bare_graph(market_profile=None)._run_signature("stock"),
            _bare_graph(market_profile="")._run_signature("stock"),
        )

    def test_signature_still_captures_the_original_dimensions(self):
        base = _bare_graph(market_profile="us")
        signature = base._run_signature("stock")
        self.assertNotEqual(signature, base._run_signature("crypto"))
        self.assertNotEqual(
            signature,
            _bare_graph(market_profile="us", selected_analysts=("market",))._run_signature(
                "stock"
            ),
        )


if __name__ == "__main__":
    unittest.main()
