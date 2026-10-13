from __future__ import annotations

from .runtime_run_serialization_fixture_support import build_serialized_run_payloads


def test_run_detail_serialization_keeps_full_logs_without_tail_fields(
    tmp_path,
    monkeypatch,
):
    _listed, detail = build_serialized_run_payloads(tmp_path, monkeypatch)

    assert len(detail["messages"]) == 10
    assert len(detail["tool_calls"]) == 10
    assert "messages_tail" not in detail
    assert "tool_calls_tail" not in detail
