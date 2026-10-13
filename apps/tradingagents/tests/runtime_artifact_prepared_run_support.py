from __future__ import annotations

from tradingagents.web.runtime_execution import apply_final_state_to_run
from tradingagents.web.runtime_sections import rebuild_grouped_sections

from .runtime_artifact_payload_support import build_runtime_artifact_payload
from .runtime_artifact_run_support import build_runtime_artifact_run


def build_runtime_artifact_prepared_run(tmp_path, monkeypatch):
    run, results_root = build_runtime_artifact_run(tmp_path, monkeypatch)
    payload = build_runtime_artifact_payload()

    apply_final_state_to_run(
        run,
        payload["final_state"],
        rebuild_grouped_sections_fn=rebuild_grouped_sections,
        ensure_section_docx_files_fn=lambda _: None,
        ensure_agent_docx_files_fn=lambda _: None,
    )

    return {
        "run": run,
        "results_root": results_root,
        "payload": payload,
    }
