from __future__ import annotations

from tradingagents.default_config import DEFAULT_CONFIG
from tradingagents.web.runtime_manager_bindings import bind_runtime_manager_private_helpers


def test_runtime_manager_bindings_attach_private_helpers(tmp_path, monkeypatch):
    results_root = tmp_path / "results"
    monkeypatch.setitem(DEFAULT_CONFIG, "results_dir", str(results_root))

    class DummyManager:
        pass

    manager = DummyManager()
    bind_runtime_manager_private_helpers(manager, results_root=DEFAULT_CONFIG["results_dir"])

    assert manager._serialize_run.__name__ == "serialize_runtime_run"
    assert manager._results_dir_for(
        {"analysis_date": "2026-05-26", "ticker": "NVDA"},
        "run-1",
    ) == results_root / "by_date" / "2026-05-26" / "NVDA" / "run-1"
    assert manager._manifest_for_run.__name__ == "build_run_manifest"
    assert manager._structured_report_for_run.__name__ == "build_run_structured_report"
    assert manager._saved_report_dir_for_run.__name__ == "resolve_run_saved_report_dir"
    assert manager._initialize_run_state.__name__ == "initialize_run_state"
    assert manager._prepare_run_for_restart.func.__name__ == "prepare_run_for_restart"
    assert manager._initialize_run_storage.func.__name__ == "_initialize_manager_run_storage"
    assert manager._persist_run_snapshot.func.__name__ == "_persist_manager_run_snapshot"
    assert not hasattr(manager, "_set_env_value")
    assert not hasattr(manager, "_persist_runtime_env")
