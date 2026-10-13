from __future__ import annotations

from .runtime_graph_execution_execute_support import execute_graph_run_with_context_bundle


def test_runtime_graph_run_emits_checkpoint_and_context_bundle_messages():
    result = execute_graph_run_with_context_bundle()

    run = result["run"]
    messages = result["messages"]
    fetched_context_bundle = result["fetched_context_bundle"]

    assert run.checkpoint_note == "체크포인트 3단계부터 이어서 실행합니다."
    assert messages[0] == ("시스템", "체크포인트 3단계부터 이어서 실행합니다.")
    assert messages[1][0] == "수집"
    assert "정보 출처를 수집하고 있습니다" in messages[1][1]
    assert messages[2][0] == "시스템"
    assert "context-service bundle 수신:" in messages[2][1]
    assert messages[3] == ("경고", "news stale")
    assert any("기업·시장 뉴스 부분 수집" in content for _, content in messages)
    assert messages[-1] == ("분석", "수집한 정보를 분석 중입니다.")
    assert fetched_context_bundle["status"] == "partial"
    assert run.context_bundle_status == "partial"
    assert run.context_bundle_warning == "news stale"
