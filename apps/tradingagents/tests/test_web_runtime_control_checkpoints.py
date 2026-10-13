from __future__ import annotations

import threading

import pytest

from tradingagents.web.runtime import AnalysisRun
from tradingagents.web.runtime_control_service import clear_runtime_checkpoints


def test_runtime_control_service_clears_checkpoints_and_blocks_active_runs():
    completed_run = AnalysisRun(
        run_id="run-1",
        request={"ticker": "NVDA", "analysis_date": "2026-05-26"},
        status="completed",
        ticker="NVDA",
    )
    active_run = AnalysisRun(
        run_id="run-2",
        request={"ticker": "NVDA", "analysis_date": "2026-05-26"},
        status="running",
        ticker="NVDA",
    )

    assert clear_runtime_checkpoints(
        threading.Lock(),
        {"run-1": completed_run},
        data_cache_dir="/tmp/cache",
        clear_all_checkpoints_fn=lambda cache_dir: 3 if cache_dir == "/tmp/cache" else 0,
    ) == 3

    with pytest.raises(RuntimeError, match="Cannot clear checkpoints while a run is in progress."):
        clear_runtime_checkpoints(
            threading.Lock(),
            {"run-2": active_run},
            data_cache_dir="/tmp/cache",
            clear_all_checkpoints_fn=lambda _cache_dir: 0,
        )
