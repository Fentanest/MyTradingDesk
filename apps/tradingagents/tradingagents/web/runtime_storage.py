from __future__ import annotations

import json
from collections.abc import Callable, Mapping
from pathlib import Path
from typing import Any, Literal

from tradingagents.report_artifacts import build_indexed_report_artifact_filename

from .docx_export import DocxSectionSpec, _build_single_section_docx
from .runtime_serialization import sanitize_request_payload


def report_generated_at(run: Any) -> str:
    return run.started_at or run.created_at


def results_dir_for(request: dict[str, Any], run_id: str, *, results_root: str) -> Path:
    return Path(results_root) / "by_date" / request["analysis_date"] / request["ticker"] / run_id


def snapshot_path_for_run(run: Any) -> Path | None:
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
    serialize_run: Callable[[Any], dict[str, Any]],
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


def _docx_output_path(
    run: Any,
    item_name: str,
    *,
    scope: Literal["section", "agent"],
) -> Path | None:
    if not run.result_dir:
        return None
    item_dir = Path(run.result_dir) / "saved_report" / f"{scope}_docx"
    item_dir.mkdir(parents=True, exist_ok=True)
    order = list(
        (run.report_sections if scope == "section" else run.agent_reports).keys()
    )
    try:
        index = order.index(item_name) + 1
    except ValueError:
        index = 99
    file_name = build_indexed_report_artifact_filename(
        run.ticker,
        report_generated_at(run),
        index,
        item_name,
        ".docx",
    )
    return item_dir / file_name


def section_docx_output_path(run: Any, section_name: str) -> Path | None:
    return _docx_output_path(run, section_name, scope="section")


def agent_docx_output_path(run: Any, agent_key: str) -> Path | None:
    return _docx_output_path(run, agent_key, scope="agent")


def _update_live_docx(
    run: Any,
    item_key: str,
    content: str,
    *,
    scope: Literal["section", "agent"],
    titles: Mapping[str, str],
) -> None:
    output_path = (
        section_docx_output_path(run, item_key)
        if scope == "section"
        else agent_docx_output_path(run, item_key)
    )
    if output_path is None or not content or not content.strip():
        return
    _build_single_section_docx(
        output_path,
        run.ticker,
        run.request.get("analysis_date", ""),
        DocxSectionSpec(
            key=item_key,
            title=titles.get(item_key, item_key),
            markdown_text=content,
        ),
        generated_at=report_generated_at(run),
    )
    docx_files = run.section_docx_files if scope == "section" else run.agent_docx_files
    docx_files[item_key] = str(output_path)


def update_live_section_docx(
    run: Any,
    section_name: str,
    content: str,
    *,
    section_titles: Mapping[str, str],
) -> None:
    _update_live_docx(
        run,
        section_name,
        content,
        scope="section",
        titles=section_titles,
    )


def update_live_agent_docx(
    run: Any,
    agent_key: str,
    content: str,
    *,
    agent_titles: Mapping[str, str],
) -> None:
    _update_live_docx(
        run,
        agent_key,
        content,
        scope="agent",
        titles=agent_titles,
    )


def _ensure_docx_files(
    run: Any,
    *,
    scope: Literal["section", "agent"],
    update_docx: Callable[[Any, str, str], None],
) -> None:
    contents = run.report_sections if scope == "section" else run.agent_reports
    docx_files = run.section_docx_files if scope == "section" else run.agent_docx_files
    for item_key, content in contents.items():
        if not content or not content.strip():
            continue
        existing = docx_files.get(item_key)
        if existing and Path(existing).exists():
            continue
        update_docx(run, item_key, content)


def ensure_section_docx_files(
    run: Any,
    *,
    update_section_docx: Callable[[Any, str, str], None],
) -> None:
    _ensure_docx_files(run, scope="section", update_docx=update_section_docx)


def ensure_agent_docx_files(
    run: Any,
    *,
    update_agent_docx: Callable[[Any, str, str], None],
) -> None:
    _ensure_docx_files(run, scope="agent", update_docx=update_agent_docx)
