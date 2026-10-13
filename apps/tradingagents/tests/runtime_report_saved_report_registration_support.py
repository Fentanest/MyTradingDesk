from __future__ import annotations


def register_runtime_saved_report_run(manager, run):
    with manager._lock:
        manager._runs[run.run_id] = run
