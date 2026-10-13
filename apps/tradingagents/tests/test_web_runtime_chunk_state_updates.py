from __future__ import annotations

from tradingagents.run_constants import (
    AGENT_AGGRESSIVE,
    AGENT_BULL_RESEARCHER,
    AGENT_CONSERVATIVE,
    AGENT_NEUTRAL,
    AGENT_PORTFOLIO_MANAGER,
    AGENT_RESEARCH_MANAGER,
    AGENT_TRADER,
)

from .runtime_chunk_updates_fixture_support import build_runtime_chunk_update_state


def test_process_chunk_updates_debate_histories_reports_and_statuses(tmp_path, monkeypatch):
    manager, run, tracker, chunk = build_runtime_chunk_update_state(tmp_path, monkeypatch)

    manager._process_chunk(run, chunk, tracker)

    assert run.investment_debate_history == "debate timeline"
    assert run.risk_debate_history == "risk timeline"
    assert run.agent_reports["market_analyst"] == "market body"
    assert run.agent_reports["bull_researcher"] == "bull body"
    assert run.agent_reports["bear_researcher"] == "bear body"
    assert run.agent_reports["research_manager"] == "research call"
    assert run.agent_reports["trader"] == "trader plan"
    assert run.agent_reports["aggressive_analyst"] == "agg body"
    assert run.agent_reports["conservative_analyst"] == "con body"
    assert run.agent_reports["neutral_analyst"] == "neu body"
    assert run.agent_reports["portfolio_manager"] == "pm call"
    assert run.agent_status[AGENT_RESEARCH_MANAGER] == "completed"
    assert run.agent_status[AGENT_TRADER] == "completed"
    assert run.agent_status[AGENT_AGGRESSIVE] == "completed"
    assert run.agent_status[AGENT_CONSERVATIVE] == "completed"
    assert run.agent_status[AGENT_NEUTRAL] == "completed"
    assert run.agent_status[AGENT_PORTFOLIO_MANAGER] == "completed"
    assert run.agent_status[AGENT_BULL_RESEARCHER] == "completed"
