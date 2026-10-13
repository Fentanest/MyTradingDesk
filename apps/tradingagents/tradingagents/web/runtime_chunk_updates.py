from __future__ import annotations

from typing import Any, Callable

from tradingagents.graph.analyst_execution import (
    AnalystWallTimeTracker,
    sync_analyst_tracker_from_chunk,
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
    ANALYST_ORDER,
    ANALYST_REPORT_MAP,
    FIXED_AGENTS,
    RESEARCH_TEAM_KEY,
)


def update_research_team_status(
    run: Any,
    status: str,
    *,
    update_agent_status: Callable[[Any, str, str], None],
) -> None:
    for agent in FIXED_AGENTS[RESEARCH_TEAM_KEY]:
        update_agent_status(run, agent, status)


def update_analyst_statuses(
    run: Any,
    chunk: dict[str, Any],
    wall_time_tracker: AnalystWallTimeTracker,
    *,
    update_individual_report: Callable[[Any, str, str], None],
    update_agent_status: Callable[[Any, str, str], None],
) -> None:
    found_active = False
    sync_analyst_tracker_from_chunk(wall_time_tracker, chunk)

    for analyst_key in ANALYST_ORDER:
        if analyst_key not in run.selected_analysts:
            continue

        agent_name = ANALYST_AGENT_NAMES[analyst_key]
        report_key = ANALYST_REPORT_MAP[analyst_key]
        individual_key = ANALYST_INDIVIDUAL_REPORT_MAP[analyst_key]

        if chunk.get(report_key):
            update_individual_report(run, individual_key, chunk[report_key])

        has_report = bool(run.agent_reports.get(individual_key))
        if has_report:
            update_agent_status(run, agent_name, "completed")
        elif not found_active:
            update_agent_status(run, agent_name, "in_progress")
            found_active = True
        else:
            update_agent_status(run, agent_name, "pending")

    if not found_active and run.selected_analysts and run.agent_status.get(AGENT_BULL_RESEARCHER) == "pending":
        update_agent_status(run, AGENT_BULL_RESEARCHER, "in_progress")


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
