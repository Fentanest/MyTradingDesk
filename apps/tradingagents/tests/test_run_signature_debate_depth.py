"""The checkpoint run signature must key on debate/risk round depth.

A deeper debate or risk round count produces a different graph shape, so a
resume of the same ticker+date must not inherit the shallower run's
checkpoint (#1089).
"""

import unittest

import pytest

from .run_signature_test_support import bare_trading_graph


@pytest.mark.unit
class RunSignatureDebateDepthTests(unittest.TestCase):
    def test_debate_round_depth_changes_signature(self):
        base = bare_trading_graph()._run_signature("stock")
        deeper = bare_trading_graph(
            config={"max_debate_rounds": 3, "max_risk_discuss_rounds": 1}
        )._run_signature("stock")
        self.assertNotEqual(base, deeper)

    def test_risk_round_depth_changes_signature(self):
        base = bare_trading_graph()._run_signature("stock")
        deeper = bare_trading_graph(
            config={"max_debate_rounds": 1, "max_risk_discuss_rounds": 5}
        )._run_signature("stock")
        self.assertNotEqual(base, deeper)

    def test_same_depth_is_stable(self):
        base = bare_trading_graph()._run_signature("stock")
        again = bare_trading_graph(
            config={"max_debate_rounds": 1, "max_risk_discuss_rounds": 1}
        )._run_signature("stock")
        self.assertEqual(base, again)


if __name__ == "__main__":
    unittest.main()
