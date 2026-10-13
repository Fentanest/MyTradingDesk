from __future__ import annotations


def build_registered_run_serialization_payloads(manager, run):
    with manager._condition:
        manager._runs[run.run_id] = run

    return manager.list_runs()[0], manager.get_run(run.run_id)
