from __future__ import annotations

from typing import Any, Callable, Mapping


def update_agent_status(
    run: Any,
    agent: str,
    status: str,
    *,
    persist_run_snapshot: Callable[[Any], None],
) -> None:
    with run.lock:
        if agent in run.agent_status:
            run.agent_status[agent] = status
    persist_run_snapshot(run)


def update_report_section(
    run: Any,
    section_name: str,
    content: str,
    *,
    update_live_section_docx: Callable[[Any, str, str], None],
    refresh_report_views_fn: Callable[[Any], None],
    persist_run_snapshot: Callable[[Any], None],
) -> None:
    if section_name not in run.report_sections or content is None:
        return
    with run.lock:
        run.report_sections[section_name] = content
        update_live_section_docx(run, section_name, content)
        refresh_report_views_fn(run)
    persist_run_snapshot(run)


def update_individual_report(
    run: Any,
    agent_key: str,
    content: str,
    *,
    update_live_agent_docx: Callable[[Any, str, str], None],
    rebuild_grouped_sections_fn: Callable[[Any], None],
    refresh_report_views_fn: Callable[[Any], None],
    ensure_section_docx_files_fn: Callable[[Any], None],
    persist_run_snapshot: Callable[[Any], None],
    individual_to_grouped_section: Mapping[str, str],
) -> None:
    if agent_key not in run.agent_reports or content is None:
        return
    with run.lock:
        run.agent_reports[agent_key] = content
        update_live_agent_docx(run, agent_key, content)
        rebuild_grouped_sections_fn(run)
        target_section = individual_to_grouped_section.get(agent_key)
        if target_section and run.report_sections.get(target_section):
            run.current_report_section = target_section
            run.current_report_markdown = run.report_sections.get(target_section)
        else:
            refresh_report_views_fn(run)
        ensure_section_docx_files_fn(run)
    persist_run_snapshot(run)
