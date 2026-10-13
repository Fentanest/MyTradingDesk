from __future__ import annotations

from tradingagents.default_config import DEFAULT_CONFIG
from tradingagents.run_constants import (
    AGENT_RESEARCH_MANAGER,
    AGENT_TRADER,
)
from tradingagents.web.runtime import AnalysisRun, TradingAgentsWebManager


def test_initialize_run_state_only_seeds_selected_analyst_sections(tmp_path, monkeypatch):
    results_root = tmp_path / "logs"
    monkeypatch.setitem(DEFAULT_CONFIG, "results_dir", str(results_root))
    monkeypatch.setattr(TradingAgentsWebManager, "_worker_loop", lambda self: None)

    manager = TradingAgentsWebManager()
    run = AnalysisRun(
        run_id="run-1",
        request={"ticker": "NVDA", "analysis_date": "2026-05-26"},
        ticker="NVDA",
        selected_analysts=["market", "news"],
    )

    manager._initialize_run_state(run)

    assert set(run.report_sections) == {
        "market_report",
        "news_report",
        "investment_plan",
        "trader_investment_plan",
        "final_trade_decision",
    }
    assert "sentiment_report" not in run.report_sections
    assert "fundamentals_report" not in run.report_sections
    assert run.agent_reports["market_analyst"] is None
    assert run.agent_reports["news_analyst"] is None
    assert run.agent_reports["bull_researcher"] is None
    assert run.agent_reports["portfolio_manager"] is None
    assert run.agent_status["시장 분석가"] == "pending"
    assert run.agent_status["뉴스 분석가"] == "pending"
    assert run.agent_status[AGENT_RESEARCH_MANAGER] == "pending"
    assert run.agent_status[AGENT_TRADER] == "pending"
    assert run.investment_debate_history is None
    assert run.risk_debate_history is None
