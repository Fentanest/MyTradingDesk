from __future__ import annotations

from .runtime_finalization_completion_support import finalize_runtime_run_fixture


def test_finalize_completed_run_sets_completed_status_and_report_handles(
    tmp_path,
    monkeypatch,
):
    run, _ = finalize_runtime_run_fixture(tmp_path, monkeypatch)

    assert run.status == "completed"
    assert run.signal == "BUY"
    assert run.wall_time_summary == "wall time"
    assert run.report_file.endswith("report.md")
    assert run.report_docx_file.endswith("report.docx")
    assert run.structured_report_file.endswith("structured.json")
    assert run.final_state_log_file.endswith("final_state_summary.json")
    assert run.section_docx_files["market_report"].endswith("market.docx")
