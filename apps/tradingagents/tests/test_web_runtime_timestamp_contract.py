"""SW-P23: UTC container, pre-09 KST instants and unknown legacy zones."""
import json
import os
import threading
from datetime import datetime, timezone

import pytest

from tradingagents.web import _runtime_clock as clock
from tradingagents.web.runtime_control_service import (
    cancel_runtime_run,
    requeue_runtime_run,
)
from tradingagents.web.runtime_events import (
    append_message_event,
    append_tool_call_event,
)
from tradingagents.web.runtime_lifecycle import prepare_run_for_restart
from tradingagents.web.runtime_model import AnalysisRun
from tradingagents.web.runtime_query_api import build_run_list_payloads
from tradingagents.web.runtime_report_access import (
    build_run_manifest,
    build_run_structured_report,
)
from tradingagents.web.runtime_restore import (
    build_legacy_summary_restore_seed,
    build_snapshot_restore_seed,
)
from tradingagents.web.runtime_worker import (
    cancel_run_status,
    fail_run,
    start_queued_run,
)

INSTANT = datetime(2026, 10, 20, 16, 30, tzinfo=timezone.utc)  # 01:30 KST
STAMP = "2026-10-20T16:30:00Z"


@pytest.fixture
def fixed_clock(monkeypatch):
    class FixedDatetime(datetime):
        @classmethod
        def now(cls, tz=None):
            return INSTANT.astimezone(tz) if tz else INSTANT.replace(tzinfo=None)
    monkeypatch.setattr(clock, "datetime", FixedDatetime)


def test_creation_worker_and_events_have_utc_zone(fixed_clock):
    run = AnalysisRun("clock", {})
    start_queued_run(run, persist_run_snapshot=lambda _: None)
    append_message_event(run, "system", "hello", persist_run_snapshot=lambda _: None)
    append_tool_call_event(run, "lookup", {}, persist_run_snapshot=lambda _: None)
    assert run.created_at == run.started_at == STAMP
    assert run.messages[-1]["timestamp"] == run.tool_calls[-1]["timestamp"] == STAMP


def test_failed_and_cancelled_completion_have_utc_zone(fixed_clock):
    run = AnalysisRun("clock", {})
    for finish in (cancel_run_status, lambda run, **kw: fail_run(run, RuntimeError("boom"), **kw)):
        finish(run, persist_run_snapshot=lambda _: None)
        assert run.completed_at == run.messages[-1]["timestamp"] == STAMP
    assert run.status == "failed"


def test_control_and_restart_events_have_utc_zone(fixed_clock):
    run = AnalysisRun("clock", {})
    condition, queue = threading.Condition(), [run.run_id]
    cancel_runtime_run(run.run_id, condition, {run.run_id: run}, queue, persist_run_snapshot_fn=lambda _: None)
    assert run.completed_at == run.messages[-1]["timestamp"] == STAMP
    requeue_runtime_run(run.run_id, condition, {run.run_id: run}, queue, persist_run_snapshot_fn=lambda _: None)
    prepare_run_for_restart(run, original_status="queued", initialize_run_state_fn=lambda _: None)
    assert all(event["timestamp"] == STAMP for event in run.messages)


@pytest.mark.parametrize("stored, expected", [("2026-08-29T09:28:37", None), ("2026-10-21T01:30:00+09:00", STAMP), (None, None)])
def test_snapshot_restore_requires_recorded_zone(tmp_path, stored, expected):
    path = tmp_path / "run_state.json"
    payload = {"run_id": "stored", "request": {"ticker": "AAPL"}, "created_at": stored,
               "started_at": stored, "completed_at": stored,
               "messages": [{"timestamp": "09:28:37", "content": "old"}],
               "tool_calls": [{"timestamp": stored, "name": "lookup"}]}
    path.write_text(json.dumps(payload))
    seed = build_snapshot_restore_seed(path)
    run = AnalysisRun(**seed.run_kwargs)
    assert run.created_at == run.started_at == run.completed_at == expected
    assert run.messages[0]["timestamp"] is None
    assert run.tool_calls[0]["timestamp"] == expected
    rows = build_run_list_payloads([run, AnalysisRun("new", {})], [], serialize_run_summary_fn=lambda r, _: r.run_id)
    assert len(rows) == 2  # null times must not break collection queries


def test_legacy_summary_mtime_does_not_prove_run_times(tmp_path):
    path = tmp_path / "by_date/2026-10-20/AAPL/legacy/final_state_summary.json"
    path.parent.mkdir(parents=True)
    path.write_text(json.dumps({"trade_date": "2026-10-20", "company_of_interest": "AAPL"}))
    for mtime in (INSTANT.timestamp(), INSTANT.timestamp() + 86400):
        os.utime(path, (mtime, mtime))
        seed = build_legacy_summary_restore_seed(path, results_dir=str(tmp_path))
        run = AnalysisRun(**seed.run_kwargs)
        assert run.created_at is None
        assert run.started_at is None
        assert run.completed_at is None
        assert run.messages[0]["timestamp"] is None
        assert run.status == "completed"
        assert run.request["ticker"] == "AAPL"
        assert run.request["analysis_date"] == "2026-10-20"


@pytest.mark.parametrize("stored", [None, STAMP])
def test_rebuilt_reports_preserve_unknown_and_recorded_times(stored):
    run = AnalysisRun("restored", {"ticker": "AAPL", "analysis_date": "2026-10-20"},
                      created_at=None, started_at=None, completed_at=stored)
    expected = "2026-10-20T16:30:00+00:00" if stored else None
    assert build_run_manifest(run)["generated_at"] == expected
    assert build_run_structured_report(run)["generated_at"] == expected


def test_successful_completion_has_utc_zone(tmp_path, monkeypatch, fixed_clock):
    from .runtime_finalization_completion_support import finalize_runtime_run_fixture
    run, _ = finalize_runtime_run_fixture(tmp_path, monkeypatch)
    assert run.completed_at == run.messages[-1]["timestamp"] == STAMP
