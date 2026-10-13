from __future__ import annotations

from .runtime_finalization_completion_support import finalize_runtime_run_fixture


def test_finalize_completed_run_sets_final_message_tail_and_agent_status(
    tmp_path,
    monkeypatch,
):
    run, _ = finalize_runtime_run_fixture(tmp_path, monkeypatch)

    assert run.final_decision_markdown == "BUY"
    assert all(value == "completed" for value in run.agent_status.values())
    assert run.current_report_section == "final_trade_decision"
    assert run.messages[-2]["content"] == "2026-05-26 분석을 완료했습니다. (BUY)"
    assert run.messages[-1]["content"] == "wall time"
