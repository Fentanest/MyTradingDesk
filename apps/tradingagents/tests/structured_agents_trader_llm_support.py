"""LLM doubles for Trader structured-output regression tests."""

from tradingagents.agents.schemas import TraderAction, TraderProposal

from .structured_llm_test_support import structured_llm


def structured_trader_llm(captured: dict, proposal: TraderProposal | None = None):
    if proposal is None:
        proposal = TraderProposal(
            action=TraderAction.BUY,
            reasoning="Strong setup.",
        )
    return structured_llm(captured, proposal)
