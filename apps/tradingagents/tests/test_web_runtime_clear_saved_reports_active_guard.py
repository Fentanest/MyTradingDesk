from __future__ import annotations

import pytest

from tradingagents.default_config import DEFAULT_CONFIG
from tradingagents.web.runtime import AnalysisRun, TradingAgentsWebManager


def test_clear_saved_reports_rejects_active_run(tmp_path, monkeypatch):
    results_root = tmp_path / "logs"
    monkeypatch.setitem(DEFAULT_CONFIG, "results_dir", str(results_root))

    manager = TradingAgentsWebManager()
    with manager._condition:
        manager._runs["run-1"] = AnalysisRun(
            run_id="run-1",
            request={"ticker": "NVDA", "analysis_date": "2026-05-26"},
            status="running",
            ticker="NVDA",
        )

    with pytest.raises(RuntimeError, match="Cannot clear saved reports while a run is queued or running."):
        manager.clear_saved_reports()
