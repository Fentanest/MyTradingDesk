from __future__ import annotations

from .prompt_contracts_test_support import read_source


def test_manager_and_researcher_prompt_contracts_keep_decision_quality_guards():
    research_manager = read_source(
        "tradingagents",
        "agents",
        "managers",
        "research_manager.py",
    )
    portfolio_manager = read_source(
        "tradingagents",
        "agents",
        "managers",
        "portfolio_manager.py",
    )
    bull_researcher = read_source(
        "tradingagents",
        "agents",
        "researchers",
        "bull_researcher.py",
    )
    bear_researcher = read_source(
        "tradingagents",
        "agents",
        "researchers",
        "bear_researcher.py",
    )

    assert "adjacent alternative" in research_manager
    assert "sizing bias" in research_manager
    assert "invalidate / revisit conditions" in research_manager

    assert "nearest alternative rating" in portfolio_manager
    assert "size bias" in portfolio_manager
    assert "invalidate / revisit conditions" in portfolio_manager

    assert "cite the supporting source class inline" in bull_researcher
    assert "decisive upside catalysts" in bull_researcher

    assert "cite the supporting source class inline" in bear_researcher
    assert "decisive downside catalysts" in bear_researcher
