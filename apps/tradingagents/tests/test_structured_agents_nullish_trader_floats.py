"""Tests for nullish-string coercion on TraderProposal optional floats.

A weak LLM may write "None"/"N/A" into an optional float field (#1058); coerce
those to None so the structured call validates instead of erroring.
"""

import pytest

from tradingagents.agents.schemas import TraderAction, TraderProposal


@pytest.mark.unit
class TestTraderNullishFloatCoercion:
    def test_trader_nullish_strings_coerce_to_none(self):
        for sentinel in ("None", "N/A", "null", "-", "", "TBD"):
            proposal = TraderProposal(
                action=TraderAction.HOLD,
                reasoning="x",
                entry_price=sentinel,
                stop_loss=sentinel,
            )
            assert proposal.entry_price is None
            assert proposal.stop_loss is None

    def test_trader_real_numeric_string_still_parses(self):
        proposal = TraderProposal(
            action=TraderAction.BUY, reasoning="x", entry_price="189.5"
        )
        assert proposal.entry_price == 189.5
