"""``thread_id`` must fold the run signature into the checkpoint key.

A different graph shape (analyst selection / depth / asset mode) must not
resume the previous run's checkpoint (#1089), and an empty signature must
stay byte-identical to the legacy two-argument key.
"""

import unittest

import pytest

from tradingagents.graph.checkpointer import thread_id

from .checkpoint_resume_state_support import DEFAULT_DATE, DEFAULT_TICKER


@pytest.mark.unit
class CheckpointSignatureThreadIdTests(unittest.TestCase):
    def test_empty_signature_is_legacy_id(self):
        self.assertEqual(
            thread_id(DEFAULT_TICKER, DEFAULT_DATE),
            thread_id(DEFAULT_TICKER, DEFAULT_DATE, ""),
        )

    def test_signature_changes_thread_id(self):
        legacy = thread_id(DEFAULT_TICKER, DEFAULT_DATE)
        sig_a = thread_id(
            DEFAULT_TICKER, DEFAULT_DATE, "analysts=market,news|asset=stock"
        )
        sig_b = thread_id(DEFAULT_TICKER, DEFAULT_DATE, "analysts=market|asset=stock")

        self.assertNotEqual(sig_a, sig_b)  # different graph shapes differ
        self.assertNotEqual(legacy, sig_a)  # signature-keyed differs from legacy
        self.assertEqual(  # same inputs are stable
            sig_a,
            thread_id(DEFAULT_TICKER, DEFAULT_DATE, "analysts=market,news|asset=stock"),
        )


if __name__ == "__main__":
    unittest.main()
