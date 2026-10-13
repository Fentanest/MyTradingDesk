from __future__ import annotations

from .runtime_read_service_meta_payload_support import build_runtime_meta_payload
from .runtime_read_service_meta_state_support import build_runtime_meta_state


def test_runtime_read_service_builds_queue_and_announcement_meta(monkeypatch):
    meta = build_runtime_meta_payload(*build_runtime_meta_state(monkeypatch, queue_items=["run-1", "run-2"]))

    assert meta["announcements"] == [{"title": "notice"}]
    assert meta["queue_length"] == 2
    assert meta["defaults"]["research_depth"] == 3
