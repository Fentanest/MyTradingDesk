from __future__ import annotations

from collections import deque

from tradingagents.web.runtime import AnalysisRun
from tradingagents.web.runtime_manager_api import clear_saved_reports_state


def test_clear_saved_reports_state_resets_runs_queue_and_persisted_roots(tmp_path):
    run_1 = AnalysisRun(
        run_id="run-1",
        request={"ticker": "NVDA", "analysis_date": "2026-05-26"},
        ticker="NVDA",
        status="completed",
        created_at="2026-05-26T12:00:00",
        completed_at="2026-05-26T12:30:00",
        market_profile="us",
        signal="BUY",
    )

    results_root = tmp_path / "logs"
    run_dir = results_root / "by_date" / "2026-05-26" / "NVDA" / "run-1"
    run_dir.mkdir(parents=True, exist_ok=True)
    (run_dir / "run_state.json").write_text("{}", encoding="utf-8")
    structured_dir = results_root / "structured" / "us" / "NVDA"
    structured_dir.mkdir(parents=True, exist_ok=True)
    (structured_dir / "2026-05-26.json").write_text("{}", encoding="utf-8")
    runs = {"run-1": run_1}
    queue = deque(["run-1"])

    cleared = clear_saved_reports_state(
        results_root=results_root,
        runs=runs,
        queue=queue,
    )

    assert cleared == {
        "cleared_runs": 1,
        "cleared_structured_reports": 1,
        "removed_roots": 2,
    }
    assert runs == {}
    assert list(queue) == []
    assert not (results_root / "by_date").exists()
    assert not (results_root / "structured").exists()
