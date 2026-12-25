from __future__ import annotations

from collections.abc import Callable
from typing import Any

from tradingagents.graph.analyst_execution import (
    AnalystWallTimeTracker,
    apply_research_team_status,
    transition_analyst_statuses,
)
from tradingagents.run_constants import (
    AGENT_AGGRESSIVE,
    AGENT_BULL_RESEARCHER,
    AGENT_CONSERVATIVE,
    AGENT_NEUTRAL,
    AGENT_PORTFOLIO_MANAGER,
    AGENT_TRADER,
    ANALYST_AGENT_NAMES,
    ANALYST_INDIVIDUAL_REPORT_MAP,
    FIXED_AGENTS,
    RESEARCH_TEAM_KEY,
)


def update_research_team_status(
    run: Any,
    status: str,
    *,
    update_agent_status: Callable[[Any, str, str], None],
) -> None:
    apply_research_team_status(
        FIXED_AGENTS[RESEARCH_TEAM_KEY],
        status,
        lambda agent, next_status: update_agent_status(run, agent, next_status),
    )


def update_analyst_statuses(
    run: Any,
    chunk: dict[str, Any],
    wall_time_tracker: AnalystWallTimeTracker,
    *,
    update_individual_report: Callable[[Any, str, str], None],
    update_agent_status: Callable[[Any, str, str], None],
) -> None:
    transition_analyst_statuses(
        selected_analysts=run.selected_analysts,
        chunk=chunk,
        agent_names=ANALYST_AGENT_NAMES,
        target_key_for=ANALYST_INDIVIDUAL_REPORT_MAP.__getitem__,
        write_report=lambda individual_key, value: update_individual_report(
            run, individual_key, value
        ),
        has_report_for=lambda individual_key: bool(
            run.agent_reports.get(individual_key)
        ),
        update_agent_status=lambda agent, status: update_agent_status(
            run, agent, status
        ),
        bull_researcher_agent=AGENT_BULL_RESEARCHER,
        is_agent_pending=lambda agent: run.agent_status.get(agent) == "pending",
        wall_time_tracker=wall_time_tracker,
    )


def apply_chunk_state_updates(
    run: Any,
    chunk: dict[str, Any],
    wall_time_tracker: AnalystWallTimeTracker,
    *,
    update_individual_report: Callable[[Any, str, str], None],
    update_agent_status: Callable[[Any, str, str], None],
) -> None:
    update_analyst_statuses(
        run,
        chunk,
        wall_time_tracker,
        update_individual_report=update_individual_report,
        update_agent_status=update_agent_status,
    )

    if chunk.get("investment_debate_state"):
        debate_state = chunk["investment_debate_state"]
        bull_hist = debate_state.get("bull_history", "").strip()
        bear_hist = debate_state.get("bear_history", "").strip()
        judge = debate_state.get("judge_decision", "").strip()
        debate_history = debate_state.get("history", "").strip()

        if debate_history:
            with run.lock:
                run.investment_debate_history = debate_history

        if bull_hist or bear_hist:
            update_research_team_status(run, "in_progress", update_agent_status=update_agent_status)
        if bull_hist:
            update_individual_report(run, "bull_researcher", bull_hist)
        if bear_hist:
            update_individual_report(run, "bear_researcher", bear_hist)
        if judge:
            update_individual_report(run, "research_manager", judge)
            update_research_team_status(run, "completed", update_agent_status=update_agent_status)
            update_agent_status(run, AGENT_TRADER, "in_progress")

    if chunk.get("trader_investment_plan"):
        update_individual_report(run, "trader", chunk["trader_investment_plan"])
        if run.agent_status.get(AGENT_TRADER) != "completed":
            update_agent_status(run, AGENT_TRADER, "completed")
            update_agent_status(run, AGENT_AGGRESSIVE, "in_progress")

    if chunk.get("risk_debate_state"):
        risk_state = chunk["risk_debate_state"]
        agg_hist = risk_state.get("aggressive_history", "").strip()
        con_hist = risk_state.get("conservative_history", "").strip()
        neu_hist = risk_state.get("neutral_history", "").strip()
        judge = risk_state.get("judge_decision", "").strip()
        risk_history = risk_state.get("history", "").strip()

        if risk_history:
            with run.lock:
                run.risk_debate_history = risk_history

        if agg_hist:
            if run.agent_status.get(AGENT_AGGRESSIVE) != "completed":
                update_agent_status(run, AGENT_AGGRESSIVE, "in_progress")
            update_individual_report(run, "aggressive_analyst", agg_hist)
        if con_hist:
            if run.agent_status.get(AGENT_CONSERVATIVE) != "completed":
                update_agent_status(run, AGENT_CONSERVATIVE, "in_progress")
            update_individual_report(run, "conservative_analyst", con_hist)
        if neu_hist:
            if run.agent_status.get(AGENT_NEUTRAL) != "completed":
                update_agent_status(run, AGENT_NEUTRAL, "in_progress")
            update_individual_report(run, "neutral_analyst", neu_hist)
        if judge and run.agent_status.get(AGENT_PORTFOLIO_MANAGER) != "completed":
            update_agent_status(run, AGENT_PORTFOLIO_MANAGER, "in_progress")
            update_individual_report(run, "portfolio_manager", judge)
            update_agent_status(run, AGENT_AGGRESSIVE, "completed")
            update_agent_status(run, AGENT_CONSERVATIVE, "completed")
            update_agent_status(run, AGENT_NEUTRAL, "completed")
            update_agent_status(run, AGENT_PORTFOLIO_MANAGER, "completed")
