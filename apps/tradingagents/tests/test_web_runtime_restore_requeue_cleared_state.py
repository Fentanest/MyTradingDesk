from __future__ import annotations

from .runtime_restore_requeue_fixture_support import restore_requeued_run


def test_manager_clears_restored_sections_and_appends_requeue_notice(tmp_path, monkeypatch):
    run = restore_requeued_run(tmp_path, monkeypatch)

    assert not any(section["markdown"] for section in run["report_sections"].values())
    assert run["messages"][-1]["content"].startswith("서버 재시작 후 이전 실행을 다시 큐에 올렸습니다.")
