from __future__ import annotations


def initialize_runtime_run_storage(manager, run):
    manager._initialize_run_storage(run)
    return run
