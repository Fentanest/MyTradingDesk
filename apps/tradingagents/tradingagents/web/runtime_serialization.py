"""Runtime run wire payloads.

The collection contract is deliberately a compact status/metadata/progress
summary and never renders Markdown.  Reusing the detail serializer for the
list was rejected because one completed analysis made every poll multi-MB.
"""

from __future__ import annotations

from typing import Any, Optional

from markdown import markdown

from tradingagents.run_constants import (
    INDIVIDUAL_REPORT_TITLES,
    REPORT_SECTION_TITLES,
)


MARKDOWN_EXTENSIONS = ["tables", "fenced_code"]
SENSITIVE_REQUEST_KEYS = {
    "provider_api_key",
    "opendart_api_key",
    "krx_openapi_key",
    "bok_ecos_api_key",
}


def build_report_sections_payload(
    run: Any,
) -> tuple[dict[str, dict[str, Any]], dict[str, dict[str, Any]], dict[str, list[dict[str, Any]]]]:
    sections = {}
    for key, value in run.report_sections.items():
        docx_path = run.section_docx_files.get(key)
        sections[key] = {
            "title": REPORT_SECTION_TITLES.get(key, key),
            "markdown": value or "",
            "html": markdown(value or "", extensions=MARKDOWN_EXTENSIONS),
            "docx_file": docx_path,
            "docx_download_url": f"/api/runs/{run.run_id}/report/sections/{key}/docx" if docx_path else None,
        }

    individual_sections = {}
    for key, value in run.agent_reports.items():
        docx_path = run.agent_docx_files.get(key)
        individual_sections[key] = {
            "title": INDIVIDUAL_REPORT_TITLES.get(key, key),
            "markdown": value or "",
            "html": markdown(value or "", extensions=MARKDOWN_EXTENSIONS),
            "docx_file": docx_path,
            "docx_download_url": f"/api/runs/{run.run_id}/report/agents/{key}/docx" if docx_path else None,
        }

    report_views = {
        "grouped": [
            {"key": key, **section}
            for key, section in sections.items()
            if section["markdown"]
        ],
        "individual": [
            {"key": key, **section}
            for key, section in individual_sections.items()
            if section["markdown"]
        ],
    }
    return sections, individual_sections, report_views


def sanitize_request_payload(request: dict[str, Any]) -> dict[str, Any]:
    return {
        key: value
        for key, value in request.items()
        if key not in SENSITIVE_REQUEST_KEYS
    }


def serialize_run_summary_payload(
    run: Any,
    *,
    queue_snapshot: list[str],
) -> dict[str, Any]:
    """Return only fields needed to render and select a run in the queue."""
    return {
        "run_id": run.run_id,
        "status": run.status,
        "created_at": run.created_at,
        "started_at": run.started_at,
        "completed_at": run.completed_at,
        "ticker": run.ticker,
        "analysis_date": run.request.get("analysis_date"),
        "asset_type": run.asset_type,
        "market_profile": run.market_profile,
        "selected_analysts": list(run.selected_analysts),
        "agent_status": dict(run.agent_status),
        "stats": dict(run.stats),
        "current_report_section": run.current_report_section,
        "queue_position": (
            queue_snapshot.index(run.run_id) + 1
            if run.run_id in queue_snapshot
            else None
        ),
    }


def serialize_run_payload(
    run: Any,
    *,
    queue_snapshot: list[str],
    combined_paths: dict[str, Optional[str]],
    include_logs: bool,
    has_saved_report_dir: bool,
) -> dict[str, Any]:
    sections, individual_sections, report_views = build_report_sections_payload(run)
    payload = {
        "run_id": run.run_id,
        "status": run.status,
        "created_at": run.created_at,
        "started_at": run.started_at,
        "completed_at": run.completed_at,
        "ticker": run.ticker,
        "asset_type": run.asset_type,
        "market_profile": run.market_profile,
        "selected_analysts": run.selected_analysts,
        "agent_status": dict(run.agent_status),
        "stats": dict(run.stats),
        "signal": run.signal,
        "wall_time_summary": run.wall_time_summary,
        "error": run.error,
        "result_dir": run.result_dir,
        "report_file": combined_paths["markdown"],
        "report_docx_file": combined_paths["docx"],
        "structured_report_file": run.structured_report_file,
        "message_log_file": run.message_log_file,
        "final_state_log_file": run.final_state_log_file,
        "checkpoint_note": run.checkpoint_note,
        "current_report_section": run.current_report_section,
        "current_report_markdown": run.current_report_markdown,
        "current_report_html": markdown(run.current_report_markdown or "", extensions=MARKDOWN_EXTENSIONS),
        "final_decision_markdown": run.final_decision_markdown,
        "final_decision_html": markdown(run.final_decision_markdown or "", extensions=MARKDOWN_EXTENSIONS),
        "investment_debate_history": run.investment_debate_history,
        "risk_debate_history": run.risk_debate_history,
        "context_bundle_received": run.context_bundle_received,
        "context_bundle_status": run.context_bundle_status,
        "context_bundle_summary": run.context_bundle_summary,
        "context_bundle_warning": run.context_bundle_warning,
        "context_bundle_source_status": dict(run.context_bundle_source_status),
        "context_bundle_recovery": dict(run.context_bundle_recovery),
        "report_sections": sections,
        "individual_report_sections": individual_sections,
        "report_views": report_views,
        "report_download_url": f"/api/runs/{run.run_id}/report" if combined_paths["markdown"] else None,
        "report_docx_download_url": f"/api/runs/{run.run_id}/report/docx" if combined_paths["docx"] else None,
        "structured_report_url": f"/api/runs/{run.run_id}/report/structured" if (run.structured_report_file or has_saved_report_dir) else None,
        "request": sanitize_request_payload(run.request),
        "queue_position": (queue_snapshot.index(run.run_id) + 1) if run.run_id in queue_snapshot else None,
    }
    if include_logs:
        payload["messages"] = list(run.messages)
        payload["tool_calls"] = list(run.tool_calls)
    else:
        payload["messages_tail"] = list(run.messages[-8:])
        payload["tool_calls_tail"] = list(run.tool_calls[-8:])
    return payload
