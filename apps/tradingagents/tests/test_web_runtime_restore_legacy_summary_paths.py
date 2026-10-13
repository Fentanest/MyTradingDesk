from __future__ import annotations

from .runtime_restore_legacy_summary_fixture_support import (
    build_runtime_manager_with_legacy_summary,
)


def test_manager_restores_legacy_summary_metadata_and_paths(tmp_path, monkeypatch):
    manager, canonical_path = build_runtime_manager_with_legacy_summary(tmp_path, monkeypatch)

    run = manager.get_run("run-legacy")

    assert run["status"] == "completed"
    assert run["ticker"] == "NVDA"
    assert run["report_file"].endswith("_complete_report.md")
    assert run["structured_report_file"] == str(canonical_path)
