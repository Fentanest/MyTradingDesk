from __future__ import annotations

from tradingagents.graph.analyst_execution import (
    apply_research_team_status,
    transition_analyst_statuses,
)
from tradingagents.run_constants import (
    ANALYST_REPORT_MAP,
    CLI_ANALYST_AGENT_NAMES,
    CLI_FIXED_AGENTS,
    CLI_REPORT_SECTIONS,
)


def update_research_team_status(message_buffer, status: str) -> None:
    """Update status for the CLI research team members."""
    apply_research_team_status(
        CLI_FIXED_AGENTS["Research Team"],
        status,
        message_buffer.update_agent_status,
    )


def update_analyst_statuses(message_buffer, chunk, wall_time_tracker=None) -> None:
    """Advance analyst statuses from the accumulated report state."""
    transition_analyst_statuses(
        selected_analysts=message_buffer.selected_analysts,
        chunk=chunk,
        agent_names=CLI_ANALYST_AGENT_NAMES,
        target_key_for=ANALYST_REPORT_MAP.__getitem__,
        write_report=message_buffer.update_report_section,
        has_report_for=lambda report_key: bool(
            message_buffer.report_sections.get(report_key)
        ),
        update_agent_status=message_buffer.update_agent_status,
        bull_researcher_agent="Bull Researcher",
        is_agent_pending=lambda agent: (
            message_buffer.agent_status.get(agent) == "pending"
        ),
        wall_time_tracker=wall_time_tracker,
    )


def count_completed_reports(report_sections, agent_status) -> int:
    count = 0
    for section in report_sections:
        if section not in CLI_REPORT_SECTIONS:
            continue
        _, finalizing_agent = CLI_REPORT_SECTIONS[section]
        has_content = report_sections.get(section) is not None
        agent_done = agent_status.get(finalizing_agent) == "completed"
        if has_content and agent_done:
            count += 1
    return count


def format_tool_args(args, max_length: int = 80) -> str:
    result = str(args)
    if len(result) > max_length:
        return result[: max_length - 3] + "..."
    return result
