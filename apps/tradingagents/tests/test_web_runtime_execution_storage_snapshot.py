from __future__ import annotations

import json
from pathlib import Path

from tradingagents.default_config import DEFAULT_CONFIG
from tradingagents.web.runtime import AnalysisRun, TradingAgentsWebManager


def test_initialize_run_storage_and_persist_snapshot_create_runtime_files(tmp_path, monkeypatch):
    results_root = tmp_path / "logs"
    monkeypatch.setitem(DEFAULT_CONFIG, "results_dir", str(results_root))
    monkeypatch.setattr(TradingAgentsWebManager, "_worker_loop", lambda self: None)

    manager = TradingAgentsWebManager()
    run = AnalysisRun(
        run_id="run-1",
        request={"ticker": "NVDA", "analysis_date": "2026-05-26"},
        ticker="NVDA",
        selected_analysts=["market"],
    )
    manager._initialize_run_state(run)

    manager._initialize_run_storage(run)
    manager._persist_run_snapshot(run)

    assert run.result_dir is not None
    assert run.message_log_file is not None
    assert Path(run.result_dir).exists()
    assert Path(run.message_log_file).exists()

    snapshot_path = Path(run.result_dir) / "run_state.json"
    assert snapshot_path.exists()
    payload = json.loads(snapshot_path.read_text(encoding="utf-8"))
    assert payload["run_id"] == "run-1"
    assert payload["ticker"] == "NVDA"
