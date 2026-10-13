from __future__ import annotations

from tradingagents.web.runtime_manager_threads import start_runtime_manager_worker


def test_start_runtime_manager_worker_uses_manager_loop_target():
    captured: dict[str, object] = {}

    class DummyThread:
        def __init__(self, *, target, daemon):
            captured["target"] = target
            captured["daemon"] = daemon

        def start(self):
            captured["started"] = True

    class DummyManager:
        def _worker_loop(self):
            return None

    manager = DummyManager()
    worker = start_runtime_manager_worker(manager, thread_cls=DummyThread)

    assert captured["target"] == manager._worker_loop
    assert captured["daemon"] is True
    assert captured["started"] is True
    assert isinstance(worker, DummyThread)
