from __future__ import annotations

from pathlib import Path

import tradingagents.web.runtime_run_service as runtime_run_service_module


def install_runtime_run_results_context_fakes(monkeypatch, run, captured):
    def fake_ensure_runtime_results_dir(*args, **kwargs):
        captured["results_dir_for_fn"] = kwargs["results_dir_for_fn"]
        return Path(run.result_dir)

    def fake_configure_graph_market_context(*args, **kwargs):
        captured["set_config_fn"] = kwargs["set_config_fn"]
        return "us"

    monkeypatch.setattr(
        runtime_run_service_module,
        "ensure_runtime_results_dir",
        fake_ensure_runtime_results_dir,
    )
    monkeypatch.setattr(
        runtime_run_service_module,
        "configure_graph_market_context",
        fake_configure_graph_market_context,
    )
