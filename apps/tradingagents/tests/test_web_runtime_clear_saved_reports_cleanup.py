from __future__ import annotations

import json

from tradingagents.default_config import DEFAULT_CONFIG
from tradingagents.web.runtime import AnalysisRun, TradingAgentsWebManager


def test_clear_saved_reports_removes_persisted_runs_and_structured_reports(tmp_path, monkeypatch):
    results_root = tmp_path / "logs"
    monkeypatch.setitem(DEFAULT_CONFIG, "results_dir", str(results_root))

    manager = TradingAgentsWebManager()

    run_dir = results_root / "by_date" / "2026-05-26" / "NVDA" / "run-1"
    run_dir.mkdir(parents=True, exist_ok=True)
    (run_dir / "run_state.json").write_text(
        json.dumps(
            {
                "run_id": "run-1",
                "status": "completed",
                "request": {"ticker": "NVDA", "analysis_date": "2026-05-26"},
            },
            ensure_ascii=False,
        ),
        encoding="utf-8",
    )

    structured_dir = results_root / "structured" / "us" / "NVDA"
    structured_dir.mkdir(parents=True, exist_ok=True)
    (structured_dir / "2026-05-26.json").write_text("{}", encoding="utf-8")

    with manager._condition:
        manager._runs["run-1"] = AnalysisRun(
            run_id="run-1",
            request={"ticker": "NVDA", "analysis_date": "2026-05-26"},
            status="completed",
            ticker="NVDA",
        )

    cleared = manager.clear_saved_reports()

    assert cleared == {
        "cleared_runs": 1,
        "cleared_structured_reports": 1,
        "removed_roots": 2,
    }
    assert not (results_root / "by_date").exists()
    assert not (results_root / "structured").exists()
    assert manager.list_runs() == []
