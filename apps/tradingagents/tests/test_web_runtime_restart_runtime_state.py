from __future__ import annotations

from .runtime_restart_state_support import build_runtime_restart_state


def test_prepare_run_for_restart_resets_runtime_fields(tmp_path, monkeypatch):
    manager, run = build_runtime_restart_state(tmp_path, monkeypatch)

    manager._prepare_run_for_restart(run, original_status="running")

    assert run.status == "queued"
    assert run.started_at is None
    assert run.completed_at is None
    assert run.request["clear_checkpoints"] is False
    assert run.signal is None
    assert run.error is None
    assert run.wall_time_summary is None
    assert run.report_file is None
    assert run.report_docx_file is None
    assert run.final_state_log_file is None
    assert run.checkpoint_note is None
    assert run.final_decision_markdown is None
    assert run.current_report_section is None
    assert run.current_report_markdown is None
    assert run.section_docx_files == {}
    assert run.agent_docx_files == {}
    assert run.investment_debate_history is None
    assert run.risk_debate_history is None
    assert run.stats == {"llm_calls": 0, "tool_calls": 0, "tokens_in": 0, "tokens_out": 0}
    assert run.processed_message_ids == set()
    assert all(value == "pending" for value in run.agent_status.values())
    assert all(value is None for value in run.report_sections.values())
    assert all(value is None for value in run.agent_reports.values())
