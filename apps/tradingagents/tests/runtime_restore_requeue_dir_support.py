from __future__ import annotations


def build_runtime_restore_requeue_run_dir(results_root):
    run_dir = results_root / "by_date" / "2026-05-26" / "NVDA" / "run-1"
    run_dir.mkdir(parents=True, exist_ok=True)
    return run_dir
