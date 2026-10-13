from __future__ import annotations

from .runtime_report_saved_report_fixture_support import build_runtime_report_manager


def test_report_accessors_return_section_and_agent_docx_handles(tmp_path, monkeypatch):
    manager, _run, run_dir, _report_path, _report_docx_path = build_runtime_report_manager(
        tmp_path,
        monkeypatch,
    )

    assert manager.get_section_docx_file("run-1", "final_trade_decision") == run_dir / "section.docx"
    assert manager.get_agent_docx_file("run-1", "market_analyst") == run_dir / "agent.docx"
