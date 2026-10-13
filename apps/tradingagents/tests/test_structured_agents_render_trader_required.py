"""Tests for required TraderProposal render fields."""

import pytest

from tradingagents.agents.schemas import TraderAction, TraderProposal, render_trader_proposal


@pytest.mark.unit
class TestRenderTraderProposalRequired:
    def test_minimal_required_fields(self):
        proposal = TraderProposal(
            action=TraderAction.HOLD,
            reasoning="Balanced setup; no edge.",
        )
        markdown = render_trader_proposal(proposal)
        assert "**Action**: Hold" in markdown
        assert "**Reasoning**: Balanced setup; no edge." in markdown
        assert "FINAL TRANSACTION PROPOSAL: **HOLD**" in markdown
