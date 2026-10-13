from __future__ import annotations

from collections import deque
import threading

from tradingagents.web.runtime import AnalysisRun
from tradingagents.web.runtime_control_service import clear_runtime_saved_reports


def test_runtime_control_service_delegates_saved_report_cleanup(tmp_path):
    completed_run = AnalysisRun(
        run_id="run-1",
        request={"ticker": "NVDA", "analysis_date": "2026-05-26"},
        status="completed",
        ticker="NVDA",
    )

    captured: dict[str, object] = {}
    result = clear_runtime_saved_reports(
        threading.Condition(),
        {"run-1": completed_run},
        deque(["run-1"]),
        results_root=tmp_path,
        clear_saved_reports_state_fn=lambda **kwargs: captured.update(kwargs) or {
            "cleared_runs": 1,
            "cleared_structured_reports": 2,
            "removed_roots": 3,
        },
    )

    assert captured["results_root"] == tmp_path
    assert result == {
        "cleared_runs": 1,
        "cleared_structured_reports": 2,
        "removed_roots": 3,
    }
