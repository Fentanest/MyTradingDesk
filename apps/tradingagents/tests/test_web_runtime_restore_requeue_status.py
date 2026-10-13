from __future__ import annotations

from .runtime_restore_requeue_fixture_support import restore_requeued_run


def test_manager_requeues_running_snapshot_as_queued_on_restore(tmp_path, monkeypatch):
    run = restore_requeued_run(tmp_path, monkeypatch)

    assert run["status"] == "queued"
    assert run["queue_position"] == 1
