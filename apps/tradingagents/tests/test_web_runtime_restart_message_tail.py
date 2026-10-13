from __future__ import annotations

from .runtime_restart_state_support import build_runtime_restart_state


def test_prepare_run_for_restart_appends_restart_note(tmp_path, monkeypatch):
    manager, run = build_runtime_restart_state(tmp_path, monkeypatch)

    manager._prepare_run_for_restart(run, original_status="running")

    assert len(run.messages) == 2
    assert run.messages[0]["content"] == "old"
    assert run.messages[-1]["type"] == "시스템"
    assert run.messages[-1]["content"] == (
        "서버 재시작 후 이전 실행을 다시 큐에 올렸습니다. 체크포인트가 꺼져 있어 처음부터 다시 실행합니다."
    )
