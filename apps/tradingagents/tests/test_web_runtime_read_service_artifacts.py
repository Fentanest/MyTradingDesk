from __future__ import annotations

import json
import threading

from tradingagents.web.runtime import AnalysisRun
from tradingagents.web.runtime_read_service import (
    resolve_runtime_report_docx_file,
    resolve_runtime_report_file,
    resolve_runtime_structured_report,
)


def test_runtime_read_service_resolves_optional_artifacts(tmp_path):
    run = AnalysisRun(
        run_id="run-new",
        request={"ticker": "NVDA", "analysis_date": "2026-05-26"},
        created_at="2026-05-26T09:00:00",
        status="completed",
        ticker="NVDA",
        market_profile="us",
    )

    saved_report_dir = tmp_path / "saved_report"
    saved_report_dir.mkdir(parents=True, exist_ok=True)
    report_path = saved_report_dir / "20260526_120000_complete_report.md"
    report_docx_path = saved_report_dir / "20260526_120000_complete_report.docx"
    structured_path = saved_report_dir / "structured_trade_plan.json"
    report_path.write_text("# report", encoding="utf-8")
    report_docx_path.write_bytes(b"docx")
    structured_path.write_text(json.dumps({"ticker": "NVDA"}), encoding="utf-8")
    run.report_file = str(report_path)
    run.report_docx_file = str(report_docx_path)

    lock = threading.Lock()
    runs = {"run-new": run}

    assert resolve_runtime_report_file("run-new", lock, runs) == report_path
    assert resolve_runtime_report_docx_file("run-new", lock, runs) == report_docx_path
    assert resolve_runtime_structured_report(
        "run-new",
        lock,
        runs,
        saved_report_dir_for_run_fn=lambda _run: saved_report_dir,
    ) == {"ticker": "NVDA"}
