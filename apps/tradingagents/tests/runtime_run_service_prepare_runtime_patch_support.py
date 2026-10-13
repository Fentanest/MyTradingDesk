from __future__ import annotations

import tradingagents.web.runtime_run_service as runtime_run_service_module

from .runtime_run_service_graph_support import FakeGraph, FakeTracker


def install_runtime_run_prepare_runtime_fake(monkeypatch, tmp_path, captured):
    graph = FakeGraph()

    def fake_prepare_runtime_execution(*args, **kwargs):
        captured["prepare_kwargs"] = kwargs
        return {
            "config": {
                "data_cache_dir": str(tmp_path / "cache"),
                "checkpoint_enabled": False,
            },
            "stats_handler": object(),
            "analyst_wall_time_tracker": FakeTracker(),
            "graph": graph,
        }

    monkeypatch.setattr(
        runtime_run_service_module,
        "prepare_runtime_execution",
        fake_prepare_runtime_execution,
    )
    return graph
