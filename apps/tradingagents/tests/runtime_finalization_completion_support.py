from __future__ import annotations

from .runtime_finalization_apply_support import apply_runtime_final_state
from .runtime_finalization_complete_support import finalize_completed_runtime_run
from .runtime_finalization_state_support import build_runtime_run_and_final_state


def finalize_runtime_run_fixture(tmp_path, monkeypatch):
    run, final_state = build_runtime_run_and_final_state(tmp_path, monkeypatch)

    apply_runtime_final_state(run, final_state)
    finalize_completed_runtime_run(tmp_path, run, final_state)
    return run, final_state
