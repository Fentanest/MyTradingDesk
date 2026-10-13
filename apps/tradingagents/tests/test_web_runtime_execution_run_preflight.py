from __future__ import annotations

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


def test_execute_runtime_run_prepares_environment_and_helper_wiring(tmp_path, monkeypatch):
    manager, run = build_runtime_manager_and_run(tmp_path, monkeypatch)
    captured: dict[str, object] = {}
    install_runtime_run_prepare_runtime_fake(monkeypatch, tmp_path, captured)
    install_runtime_run_results_context_fakes(monkeypatch, run, captured)
    install_runtime_run_graph_execution_fake(monkeypatch, captured)
    cleared = install_runtime_run_artifact_fakes(monkeypatch, run, captured)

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

    assert cleared == [str(tmp_path / "cache")]
    assert captured["prepare_kwargs"]["append_message_fn"] == manager._append_message
    assert captured["prepare_kwargs"]["update_agent_status_fn"] == manager._update_agent_status
    assert captured["results_dir_for_fn"] == manager._results_dir_for
    assert captured["graph_run_append_message_fn"] == manager._append_message
    assert captured["graph_run_process_chunk_fn"] == manager._process_chunk
