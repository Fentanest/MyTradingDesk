from __future__ import annotations

from .runtime_restore_legacy_summary_fixture_support import (
    build_runtime_manager_with_legacy_summary,
)


def test_manager_restores_legacy_summary_individual_report_sections(tmp_path, monkeypatch):
    manager, _canonical_path = build_runtime_manager_with_legacy_summary(tmp_path, monkeypatch)

    run = manager.get_run("run-legacy")

    assert run["individual_report_sections"]["bull_researcher"]["markdown"] == "bull body"
    assert run["individual_report_sections"]["trader"]["markdown"] == "trader body"
    assert run["individual_report_sections"]["portfolio_manager"]["markdown"] == "pm body"
