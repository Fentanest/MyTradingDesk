from __future__ import annotations

import json
from pathlib import Path

from tradingagents.default_config import DEFAULT_CONFIG
from tradingagents.web.runtime_run_service import execute_runtime_run
from tradingagents.web.runtime_sections import rebuild_grouped_sections, refresh_report_views

from .runtime_run_manager_test_support import build_runtime_manager_and_run
from .runtime_run_service_artifact_patch_support import (
    install_runtime_run_artifact_fakes,
)
from .runtime_run_service_graph_execution_patch_support import (
    install_runtime_run_graph_execution_fake,
)
from .runtime_run_service_prepare_runtime_patch_support import (
    install_runtime_run_prepare_runtime_fake,
)
from .runtime_run_service_results_context_patch_support import (
    install_runtime_run_results_context_fakes,
)


def test_execute_runtime_run_completes_run_and_persists_snapshot(tmp_path, monkeypatch):
    manager, run = build_runtime_manager_and_run(tmp_path, monkeypatch)
    captured: dict[str, object] = {}
    install_runtime_run_prepare_runtime_fake(monkeypatch, tmp_path, captured)
    install_runtime_run_results_context_fakes(monkeypatch, run, captured)
    install_runtime_run_graph_execution_fake(monkeypatch, captured)
    install_runtime_run_artifact_fakes(monkeypatch, run, captured)

    execute_runtime_run(
        run,
        default_config=DEFAULT_CONFIG,
        append_message_fn=manager._append_message,
        update_agent_status_fn=manager._update_agent_status,
        process_chunk_fn=manager._process_chunk,
        ensure_section_docx_files_fn=manager._ensure_section_docx_files,
        ensure_agent_docx_files_fn=manager._ensure_agent_docx_files,
        rebuild_grouped_sections_fn=rebuild_grouped_sections,
        refresh_report_views_fn=refresh_report_views,
        persist_run_snapshot_fn=manager._persist_run_snapshot,
        results_dir_for_fn=manager._results_dir_for,
    )

    assert captured["artifact_kwargs"]["market_profile"] == "us"
    assert run.status == "completed"
    assert run.signal == "BUY"
    assert run.wall_time_summary == "wall summary"
    assert run.current_report_section == "final_trade_decision"
    assert "Final" in (run.current_report_markdown or "")

    snapshot_path = Path(run.result_dir) / "run_state.json"
    payload = json.loads(snapshot_path.read_text(encoding="utf-8"))
    assert payload["status"] == "completed"
    assert payload["signal"] == "BUY"
