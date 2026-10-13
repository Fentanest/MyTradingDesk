from __future__ import annotations

from .runtime_chunk_updates_chunk_support import build_runtime_chunk_payload
from .runtime_chunk_updates_manager_support import build_runtime_chunk_update_manager
from .runtime_chunk_updates_tracker_support import build_runtime_chunk_tracker


def build_runtime_chunk_update_state(tmp_path, monkeypatch):
    manager, run = build_runtime_chunk_update_manager(tmp_path, monkeypatch)
    tracker = build_runtime_chunk_tracker(run.selected_analysts)
    chunk = build_runtime_chunk_payload()
    return manager, run, tracker, chunk
