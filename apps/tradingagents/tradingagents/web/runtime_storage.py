from __future__ import annotations

import json
from pathlib import Path
from typing import Any, Callable, Dict, Mapping, Optional

from tradingagents.report_artifacts import build_indexed_report_artifact_filename

from .docx_export import DocxSectionSpec, _build_single_section_docx
from .runtime_serialization import sanitize_request_payload


def report_generated_at(run: Any) -> str:
    return run.started_at or run.created_at


def results_dir_for(request: Dict[str, Any], run_id: str, *, results_root: str) -> Path:
    return Path(results_root) / "by_date" / request["analysis_date"] / request["ticker"] / run_id


def snapshot_path_for_run(run: Any) -> Optional[Path]:
    if not run.result_dir:
        return None
    return Path(run.result_dir) / "run_state.json"


def initialize_run_storage(run: Any, *, results_dir: Path) -> None:
    results_dir.mkdir(parents=True, exist_ok=True)
    (results_dir / "reports").mkdir(parents=True, exist_ok=True)
    log_file = results_dir / "message_tool.log"
    log_file.touch(exist_ok=True)
    run.result_dir = str(results_dir)
    run.message_log_file = str(log_file)


def persist_run_snapshot(
    run: Any,
    *,
    serialize_run: Callable[[Any], Dict[str, Any]],
) -> None:
    snapshot_path = snapshot_path_for_run(run)
    if snapshot_path is None:
        return
    snapshot_path.parent.mkdir(parents=True, exist_ok=True)
    payload = serialize_run(run)
    if getattr(run, "submitted_request", None) is not None:
        payload["submitted_request"] = sanitize_request_payload(run.submitted_request)
    snapshot_path.write_text(
        json.dumps(payload, ensure_ascii=False, indent=2),
        encoding="utf-8",
    )


def section_docx_output_path(run: Any, section_name: str) -> Optional[Path]:
    if not run.result_dir:
        return None
    section_dir = Path(run.result_dir) / "saved_report" / "section_docx"
    section_dir.mkdir(parents=True, exist_ok=True)
    section_order = list(run.report_sections.keys())
    try:
        index = section_order.index(section_name) + 1
    except ValueError:
        index = 99
    file_name = build_indexed_report_artifact_filename(
        run.ticker,
        report_generated_at(run),
        index,
        section_name,
        ".docx",
    )
    return section_dir / file_name


def agent_docx_output_path(run: Any, agent_key: str) -> Optional[Path]:
    if not run.result_dir:
        return None
    agent_dir = Path(run.result_dir) / "saved_report" / "agent_docx"
    agent_dir.mkdir(parents=True, exist_ok=True)
    agent_order = list(run.agent_reports.keys())
    try:
        index = agent_order.index(agent_key) + 1
    except ValueError:
        index = 99
    file_name = build_indexed_report_artifact_filename(
        run.ticker,
        report_generated_at(run),
        index,
        agent_key,
        ".docx",
    )
    return agent_dir / file_name


def update_live_section_docx(
    run: Any,
    section_name: str,
    content: str,
    *,
    section_titles: Mapping[str, str],
) -> None:
    output_path = section_docx_output_path(run, section_name)
    if output_path is None or not content or not content.strip():
        return
    _build_single_section_docx(
        output_path,
        run.ticker,
        run.request.get("analysis_date", ""),
        DocxSectionSpec(
            key=section_name,
            title=section_titles.get(section_name, section_name),
            markdown_text=content,
        ),
        generated_at=report_generated_at(run),
    )
    run.section_docx_files[section_name] = str(output_path)


def update_live_agent_docx(
    run: Any,
    agent_key: str,
    content: str,
    *,
    agent_titles: Mapping[str, str],
) -> None:
    output_path = agent_docx_output_path(run, agent_key)
    if output_path is None or not content or not content.strip():
        return
    _build_single_section_docx(
        output_path,
        run.ticker,
        run.request.get("analysis_date", ""),
        DocxSectionSpec(
            key=agent_key,
            title=agent_titles.get(agent_key, agent_key),
            markdown_text=content,
        ),
        generated_at=report_generated_at(run),
    )
    run.agent_docx_files[agent_key] = str(output_path)


def ensure_section_docx_files(
    run: Any,
    *,
    update_section_docx: Callable[[Any, str, str], None],
) -> None:
    for section_name, content in run.report_sections.items():
        if not content or not content.strip():
            continue
        existing = run.section_docx_files.get(section_name)
        if existing and Path(existing).exists():
            continue
        update_section_docx(run, section_name, content)


def ensure_agent_docx_files(
    run: Any,
    *,
    update_agent_docx: Callable[[Any, str, str], None],
) -> None:
    for agent_key, content in run.agent_reports.items():
        if not content or not content.strip():
            continue
        existing = run.agent_docx_files.get(agent_key)
        if existing and Path(existing).exists():
            continue
        update_agent_docx(run, agent_key, content)
