from __future__ import annotations

from .runtime_chunk_events_fixture_support import build_runtime_chunk_event_fixture


def test_process_chunk_deduplicates_messages(tmp_path, monkeypatch):
    manager, run, tracker, chunk = build_runtime_chunk_event_fixture(tmp_path, monkeypatch)

    manager._process_chunk(run, chunk, tracker)
    manager._process_chunk(run, chunk, tracker)

    assert len(run.messages) == 1
    assert run.messages[0]["content"] == "hello world"
    assert "msg-1" in run.processed_message_ids
