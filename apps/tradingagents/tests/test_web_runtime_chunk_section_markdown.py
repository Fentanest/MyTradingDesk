from __future__ import annotations

from .runtime_chunk_updates_fixture_support import build_runtime_chunk_update_state


def test_process_chunk_updates_current_report_section_and_markdown(tmp_path, monkeypatch):
    manager, run, tracker, chunk = build_runtime_chunk_update_state(tmp_path, monkeypatch)

    manager._process_chunk(run, chunk, tracker)

    assert run.current_report_section == "final_trade_decision"
    assert "리스크 토론 흐름" in (run.current_report_markdown or "")
    assert "포트폴리오 매니저 결정" in (run.current_report_markdown or "")
