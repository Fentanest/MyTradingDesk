from __future__ import annotations

from collections import deque
import threading

from tradingagents.default_config import DEFAULT_CONFIG
from tradingagents.web.runtime import AnalysisRun
from tradingagents.web.runtime_control_service import submit_runtime_run


def test_runtime_control_service_submits_run_into_queue_and_persists_snapshot():
    condition = threading.Condition()
    runs: dict[str, AnalysisRun] = {}
    queue = deque()
    run = AnalysisRun(
        run_id="run-1",
        request={"ticker": "NVDA", "analysis_date": "2026-05-26"},
        ticker="NVDA",
    )
    initialized: list[str] = []
    stored: list[str] = []
    persisted: list[str] = []

    run_id = submit_runtime_run(
        {"ticker": "NVDA"},
        condition,
        runs,
        queue,
        analysis_run_cls=AnalysisRun,
        analyst_options=[],
        analyst_order=[],
        provider_metadata={},
        default_config=DEFAULT_CONFIG,
        normalize_ticker_symbol_fn=lambda ticker: ticker,
        detect_asset_type_fn=lambda _ticker: "stock",
        default_backend_url_fn=lambda _provider: None,
        initialize_run_state_fn=lambda candidate: initialized.append(candidate.run_id),
        initialize_run_storage_fn=lambda candidate: stored.append(candidate.run_id),
        persist_run_snapshot_fn=lambda candidate: persisted.append(candidate.run_id),
        run_id_factory=lambda: "ignored",
        build_submitted_run_fn=lambda *args, **kwargs: run,
    )

    assert run_id == "run-1"
    assert initialized == ["run-1"]
    assert stored == ["run-1"]
    assert persisted == ["run-1"]
    assert runs["run-1"] is run
    assert list(queue) == ["run-1"]
