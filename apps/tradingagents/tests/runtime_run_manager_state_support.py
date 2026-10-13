from __future__ import annotations


def initialize_runtime_run_state(manager, run):
    manager._initialize_run_state(run)
    return run
