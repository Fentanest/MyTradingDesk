from __future__ import annotations

import tradingagents.web.runtime_run_service as runtime_run_service_module


def install_runtime_run_checkpoint_clear_fake(monkeypatch):
    cleared = []
    monkeypatch.setattr(
        runtime_run_service_module,
        "clear_all_checkpoints",
        lambda cache_dir: cleared.append(cache_dir) or 2,
    )
    return cleared
