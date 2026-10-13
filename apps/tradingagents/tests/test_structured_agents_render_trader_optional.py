"""Tests for optional TraderProposal render fields."""

import pytest

from tradingagents.agents.schemas import TraderAction, TraderProposal, render_trader_proposal


@pytest.mark.unit
class TestRenderTraderProposalOptional:
    def test_optional_fields_included_when_present(self):
        proposal = TraderProposal(
            action=TraderAction.BUY,
            reasoning="Strong technicals + fundamentals.",
            entry_price=189.5,
            stop_loss=178.0,
            position_sizing="6% of portfolio",
        )
        markdown = render_trader_proposal(proposal)
        assert "**Action**: Buy" in markdown
        assert "**Entry Price**: 189.5" in markdown
        assert "**Stop Loss**: 178.0" in markdown
        assert "**Position Sizing**: 6% of portfolio" in markdown
        assert "FINAL TRANSACTION PROPOSAL: **BUY**" in markdown

    def test_optional_fields_omitted_when_absent(self):
        proposal = TraderProposal(action=TraderAction.SELL, reasoning="Guidance cut.")
        markdown = render_trader_proposal(proposal)
        assert "Entry Price" not in markdown
        assert "Stop Loss" not in markdown
        assert "Position Sizing" not in markdown
        assert "FINAL TRANSACTION PROPOSAL: **SELL**" in markdown
