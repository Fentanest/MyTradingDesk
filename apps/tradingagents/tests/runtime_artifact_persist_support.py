from __future__ import annotations

from pathlib import Path

import tradingagents.web.runtime as runtime_module
from tradingagents.web.runtime_artifacts import persist_runtime_artifacts

from .runtime_artifact_prepared_run_support import build_runtime_artifact_prepared_run


def build_runtime_artifact_bundle(tmp_path, monkeypatch):
    prepared = build_runtime_artifact_prepared_run(tmp_path, monkeypatch)
    run = prepared["run"]
    results_root = prepared["results_root"]
    payload = prepared["payload"]

    return persist_runtime_artifacts(
        payload["final_state"],
        run=run,
        request=run.request,
        results_dir=Path(run.result_dir),
        results_root=str(results_root),
        market_profile="us",
        signal=payload["signal"],
        report_generated_at=payload["report_generated_at"],
        context_bundle=payload["context_bundle"],
        report_section_titles=runtime_module.REPORT_SECTION_TITLES,
    )
