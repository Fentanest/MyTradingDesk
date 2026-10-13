from __future__ import annotations

from .runtime_finalization_payload_support import build_runtime_finalization_payload
from .runtime_finalization_run_support import build_runtime_finalization_run


def build_runtime_run_and_final_state(tmp_path, monkeypatch):
    return (
        build_runtime_finalization_run(tmp_path, monkeypatch),
        build_runtime_finalization_payload(),
    )
