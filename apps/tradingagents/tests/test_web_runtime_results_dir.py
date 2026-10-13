from __future__ import annotations

from tradingagents.web.runtime_setup import ensure_runtime_results_dir

from .runtime_prepare_execution_state_support import make_runtime_prepare_run


def test_runtime_setup_ensure_results_dir_creates_report_directory(tmp_path):
    run = make_runtime_prepare_run()

    results_dir = ensure_runtime_results_dir(
        run,
        {"ticker": "005930.KS"},
        results_dir_for_fn=lambda _request, _run_id: tmp_path / "result-dir",
    )

    assert results_dir == tmp_path / "result-dir"
    assert results_dir.exists()
    assert (results_dir / "reports").exists()
