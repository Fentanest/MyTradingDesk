from __future__ import annotations

from .runtime_chunk_events_message_support import build_runtime_chunk_event_payload
from .runtime_chunk_events_manager_support import build_runtime_chunk_event_manager
from .runtime_chunk_events_tracker_support import build_runtime_chunk_event_tracker


def build_runtime_chunk_event_fixture(tmp_path, monkeypatch):
    manager, run = build_runtime_chunk_event_manager(tmp_path, monkeypatch)
    tracker = build_runtime_chunk_event_tracker(run.selected_analysts)
    chunk = build_runtime_chunk_event_payload()
    return manager, run, tracker, chunk
