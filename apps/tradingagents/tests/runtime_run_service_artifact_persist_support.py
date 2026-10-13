from __future__ import annotations

from pathlib import Path

import tradingagents.web.runtime_run_service as runtime_run_service_module


def install_runtime_run_artifact_persist_fake(monkeypatch, run, captured):
    def fake_persist_runtime_artifacts(*args, **kwargs):
        saved_report_dir = Path(run.result_dir) / "saved_report"
        saved_report_dir.mkdir(parents=True, exist_ok=True)
        report_file = saved_report_dir / "report.md"
        report_docx_file = saved_report_dir / "report.docx"
        structured_report_file = saved_report_dir / "structured_trade_plan.json"
        final_state_log = Path(run.result_dir) / "final_state_summary.json"
        captured["artifact_kwargs"] = kwargs
        return {
            "report_file": report_file,
            "report_docx_file": report_docx_file,
            "section_docx_files": {},
            "canonical_structured_report_file": structured_report_file,
            "final_state_log": final_state_log,
        }

    monkeypatch.setattr(
        runtime_run_service_module,
        "persist_runtime_artifacts",
        fake_persist_runtime_artifacts,
    )
