from __future__ import annotations

from pathlib import Path

from .runtime_report_updates_manager_support import build_runtime_report_manager


def test_live_report_updates_materialize_section_and_agent_docx(tmp_path, monkeypatch):
    manager, run = build_runtime_report_manager(tmp_path, monkeypatch)

    manager._update_report_section(run, "market_report", "# Market\nbody")
    manager._update_individual_report(run, "market_analyst", "# Analyst\nbody")

    section_path = Path(run.section_docx_files["market_report"])
    agent_path = Path(run.agent_docx_files["market_analyst"])
    assert section_path.exists()
    assert agent_path.exists()
    assert section_path.suffix == ".docx"
    assert agent_path.suffix == ".docx"
