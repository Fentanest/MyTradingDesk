from __future__ import annotations

from tradingagents.web.runtime_manager_threads import bootstrap_runtime_manager


def test_bootstrap_runtime_manager_loads_runs_before_worker_start():
    events: list[str] = []

    class DummyManager:
        def _load_persisted_runs(self):
            events.append("load")

    manager = DummyManager()

    def fake_start_worker(candidate):
        assert candidate is manager
        events.append("start")
        return "worker"

    bootstrap_runtime_manager(manager, start_worker_fn=fake_start_worker)

    assert events == ["load", "start"]
    assert manager._worker == "worker"
