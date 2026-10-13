from __future__ import annotations

from tradingagents.graph.analyst_execution import sync_analyst_tracker_from_chunk
from tradingagents.run_constants import (
    ANALYST_ORDER,
    ANALYST_REPORT_MAP,
    CLI_ANALYST_AGENT_NAMES,
    CLI_FIXED_AGENTS,
    CLI_REPORT_SECTIONS,
)


def update_research_team_status(message_buffer, status: str) -> None:
    """Update status for the CLI research team members."""
    for agent in CLI_FIXED_AGENTS["Research Team"]:
        message_buffer.update_agent_status(agent, status)


def update_analyst_statuses(message_buffer, chunk, wall_time_tracker=None) -> None:
    """Advance analyst statuses from the accumulated report state."""
    selected = message_buffer.selected_analysts
    found_active = False

    if wall_time_tracker is not None:
        sync_analyst_tracker_from_chunk(wall_time_tracker, chunk)

    for analyst_key in ANALYST_ORDER:
        if analyst_key not in selected:
            continue

        agent_name = CLI_ANALYST_AGENT_NAMES[analyst_key]
        report_key = ANALYST_REPORT_MAP[analyst_key]

        if chunk.get(report_key):
            message_buffer.update_report_section(report_key, chunk[report_key])

        has_report = bool(message_buffer.report_sections.get(report_key))
        if has_report:
            message_buffer.update_agent_status(agent_name, "completed")
        elif not found_active:
            message_buffer.update_agent_status(agent_name, "in_progress")
            found_active = True
        else:
            message_buffer.update_agent_status(agent_name, "pending")

    if not found_active and selected:
        if message_buffer.agent_status.get("Bull Researcher") == "pending":
            message_buffer.update_agent_status("Bull Researcher", "in_progress")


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
