from __future__ import annotations

from .runtime_chunk_events_fixture_support import build_runtime_chunk_event_fixture


def test_process_chunk_records_tool_calls_and_log_output(tmp_path, monkeypatch):
    manager, run, tracker, chunk = build_runtime_chunk_event_fixture(tmp_path, monkeypatch)

    manager._process_chunk(run, chunk, tracker)
    manager._process_chunk(run, chunk, tracker)

    assert len(run.tool_calls) == 1
    assert run.tool_calls[0]["name"] == "fetch_quote"
    assert run.tool_calls[0]["args"] == '{"ticker": "NVDA"}'

    assert run.message_log_file is not None
    log_text = open(run.message_log_file, encoding="utf-8").read()
    assert "[System] hello world" in log_text
    assert '[Tool Call] fetch_quote({"ticker": "NVDA"})' in log_text
