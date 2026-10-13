"""Portfolio-manager structured markdown decision-output regression."""

from tradingagents.agents.managers.portfolio_manager import create_portfolio_manager
from tradingagents.agents.schemas import PortfolioDecision, PortfolioRating

from .memory_log_pm_llm_support import _structured_pm_llm
from .memory_log_pm_state_support import _make_pm_state


def test_pm_returns_rendered_markdown_with_rating():
    """Structured PortfolioDecision payloads are rendered to parseable markdown."""
    captured = {}
    decision = PortfolioDecision(
        rating=PortfolioRating.OVERWEIGHT,
        executive_summary="Build position gradually over the next two weeks.",
        investment_thesis="AI capex cycle remains intact; institutional flows constructive.",
        price_target=215.0,
        time_horizon="3-6 months",
    )
    llm = _structured_pm_llm(captured, decision)
    pm_node = create_portfolio_manager(llm)
    result = pm_node(_make_pm_state())
    md = result["final_trade_decision"]
    assert "**Rating**: Overweight" in md
    assert "**Executive Summary**: Build position gradually" in md
    assert "**Investment Thesis**: AI capex cycle" in md
    assert "**Price Target**: 215.0" in md
    assert "**Time Horizon**: 3-6 months" in md
