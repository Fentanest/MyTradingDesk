"""Submission retries reuse retained runs in the 24h comparison window."""
from concurrent.futures import ThreadPoolExecutor
from datetime import timedelta
import threading
import json

from fastapi.testclient import TestClient

import tradingagents.web.app as app_module
from tradingagents.web._runtime_clock import iso_timestamp, utc_now
from tradingagents.web.runtime import TradingAgentsWebManager

from .runtime_run_manager_bootstrap_support import build_runtime_run_manager


PAYLOAD = {
    "ticker": "NVDA", "analysis_date": "2026-05-26", "analysts": ["market"],
    "llm_provider": "openai", "quick_model": "gpt-fast", "deep_model": "gpt-deep",
    "client_request_id": "submission-1",
}


def client_and_manager(tmp_path, monkeypatch):
    manager, _ = build_runtime_run_manager(tmp_path, monkeypatch)
    monkeypatch.setattr(app_module, "manager", manager)
    return TestClient(app_module.app), manager


def test_same_id_concurrent_retry_and_restored_run_create_only_one(tmp_path, monkeypatch):
    client, manager = client_and_manager(tmp_path, monkeypatch)
    ready = threading.Barrier(2)

    def submit(_):
        ready.wait(timeout=5)
        return client.post("/api/runs", json=PAYLOAD)

    with ThreadPoolExecutor(max_workers=2) as pool:
        first, retry = list(pool.map(submit, range(2)))
    assert first.status_code == retry.status_code == 202
    assert first.json() == retry.json()
    run_id = first.json()["run_id"]
    assert first.json() == {"run_id": run_id, "status": "queued"}
    assert list(manager._runs) == list(manager._queue) == [run_id]
    run = manager._runs[run_id]
    run.status = "completed"
    manager._persist_run_snapshot(run)

    restored = TradingAgentsWebManager()  # real snapshot/restore path; worker disabled
    monkeypatch.setattr(app_module, "manager", restored)
    response = client.post("/api/runs", json=PAYLOAD)
    assert response.status_code == 202
    assert response.json() == {"run_id": run_id, "status": "completed"}
    assert list(restored._runs) == [run_id]
    assert not restored._queue
    assert len(list(tmp_path.rglob("run_state.json"))) == 1


def test_no_id_preserves_independent_submissions_and_response(tmp_path, monkeypatch):
    client, manager = client_and_manager(tmp_path, monkeypatch)
    payload = {k: v for k, v in PAYLOAD.items() if k != "client_request_id"}
    first, second = [client.post("/api/runs", json=payload) for _ in range(2)]
    assert first.status_code == second.status_code == 202
    assert set(first.json()) == set(second.json()) == {"run_id"}
    assert first.json()["run_id"] != second.json()["run_id"]
    assert len(manager._runs) == len(manager._queue) == 2


def test_retry_after_restart_compares_original_clear_checkpoints(tmp_path, monkeypatch):
    client, manager = client_and_manager(tmp_path, monkeypatch)
    payload = {**PAYLOAD, "clear_checkpoints": True}
    first = client.post("/api/runs", json=payload)
    assert first.status_code == 202
    run_id = first.json()["run_id"]
    snapshot_path, = tmp_path.rglob("run_state.json")
    snapshot = json.loads(snapshot_path.read_text())
    assert snapshot.pop("submitted_request")["clear_checkpoints"] is True
    # A pre-fix queued snapshot must capture its input before restart changes it.
    snapshot_path.write_text(json.dumps(snapshot))

    for _ in range(2):
        restored = TradingAgentsWebManager()  # worker disabled by existing fixture
        monkeypatch.setattr(app_module, "manager", restored)
        run = restored._runs[run_id]
        assert run.request["clear_checkpoints"] is False
        assert run.submitted_request["clear_checkpoints"] is True
        retry = client.post("/api/runs", json=payload)
        assert retry.status_code == 202
        assert retry.json() == first.json()
        changed = client.post("/api/runs", json={**payload, "clear_checkpoints": False})
        assert changed.status_code == 409
        assert list(restored._runs) == list(restored._queue) == [run_id]
        restored._persist_run_snapshot(run)
    assert len(list(tmp_path.rglob("run_state.json"))) == 1


def test_same_id_changed_analysis_input_is_409(tmp_path, monkeypatch):
    client, manager = client_and_manager(tmp_path, monkeypatch)
    first = client.post("/api/runs", json=PAYLOAD)
    assert first.status_code == 202
    for changed in ({"research_depth": 5}, {"ticker": "AAPL"}):
        response = client.post("/api/runs", json={**PAYLOAD, **changed})
        assert response.status_code == 409
    assert list(manager._runs) == list(manager._queue) == [first.json()["run_id"]]


def test_key_expires_at_24_hours(tmp_path, monkeypatch):
    client, manager = client_and_manager(tmp_path, monkeypatch)
    first = client.post("/api/runs", json=PAYLOAD)
    run = manager._runs[first.json()["run_id"]]
    run.created_at = iso_timestamp(utc_now() - timedelta(hours=24))
    second = client.post("/api/runs", json=PAYLOAD)
    assert second.status_code == 202
    assert second.json()["run_id"] != first.json()["run_id"]
    assert len(manager._queue) == 2


def test_client_request_id_string_length_contract(tmp_path, monkeypatch):
    client, manager = client_and_manager(tmp_path, monkeypatch)
    for value in ("", "x" * 129, 123):
        assert client.post("/api/runs", json={**PAYLOAD, "client_request_id": value}).status_code == 422
    assert not manager._runs
    for value in ("x", "x" * 128):
        assert client.post("/api/runs", json={**PAYLOAD, "client_request_id": value}).status_code == 202
