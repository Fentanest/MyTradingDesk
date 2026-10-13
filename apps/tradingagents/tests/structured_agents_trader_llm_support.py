"""LLM doubles for Trader structured-output regression tests."""

from unittest.mock import MagicMock

from tradingagents.agents.schemas import TraderAction, TraderProposal


def structured_trader_llm(captured: dict, proposal: TraderProposal | None = None):
    if proposal is None:
        proposal = TraderProposal(
            action=TraderAction.BUY,
            reasoning="Strong setup.",
        )
    structured = MagicMock()
    structured.invoke.side_effect = lambda prompt: (
        captured.__setitem__("prompt", prompt) or proposal
    )
    llm = MagicMock()
    llm.with_structured_output.return_value = structured
    return llm
