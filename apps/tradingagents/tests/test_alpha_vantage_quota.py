"""C6 quota ledger and transport tests; every HTTP sender is a local mock."""

from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone
import json

from fastapi.testclient import TestClient
import pytest
import requests

from tradingagents.dataflows.alpha_vantage_transport import (
    alpha_vantage_ledger_path,
    alpha_vantage_quota_status,
    record_alpha_vantage_send,
    send_alpha_vantage_request,
)
import tradingagents.web.app as app_module


class FakeResponse:
    def __init__(self, payload: object) -> None:
        self._payload = payload
        self.text = json.dumps(payload)

    def json(self) -> object:
        return self._payload


def test_et_day_and_rolling_windows_use_explicit_new_york_zone(
    tmp_path, monkeypatch
) -> None:
    monkeypatch.setenv("TRADINGAGENTS_STATE_DIR", str(tmp_path))
    current = datetime(2026, 9, 1, 5, 0, tzinfo=timezone.utc)  # 01:00 EDT
    record_alpha_vantage_send("SAME_ET_DAY", now=current - timedelta(minutes=30))
    record_alpha_vantage_send("PREVIOUS_ET_DAY", now=current - timedelta(hours=2))

    status = alpha_vantage_quota_status(now=current)

    assert status == {
        "et_day_calls": 1,
        "rolling_24h_calls": 2,
        "rate_limit_detected_at": None,
        "estimated_remaining": 23,
        "authoritative": False,
    }


def test_transport_records_before_mock_send_and_latches_rate_limit(
    tmp_path, monkeypatch
) -> None:
    monkeypatch.setenv("TRADINGAGENTS_STATE_DIR", str(tmp_path))
    current = datetime(2026, 9, 1, 14, 0, tzinfo=timezone.utc)

    def sender(*_args, **_kwargs):
        assert alpha_vantage_quota_status(now=current)["rolling_24h_calls"] == 1
        return FakeResponse(
            {"Information": "The API rate limit is 25 requests per day."}
        )

    response = send_alpha_vantage_request(
        function_name="EARNINGS_CALL_TRANSCRIPT",
        params={"apikey": "must-not-be-persisted", "symbol": "IBM"},
        sender=sender,
        now=current,
    )

    assert response.json()["Information"]
    assert alpha_vantage_quota_status(now=current) == {
        "et_day_calls": 1,
        "rolling_24h_calls": 1,
        "rate_limit_detected_at": "2026-09-01T14:00:00Z",
        "estimated_remaining": 0,
        "authoritative": False,
    }
    ledger = alpha_vantage_ledger_path().read_text(encoding="utf-8")
    assert "must-not-be-persisted" not in ledger
    assert '"symbol"' not in ledger


def test_failed_mock_send_is_still_counted(tmp_path, monkeypatch) -> None:
    monkeypatch.setenv("TRADINGAGENTS_STATE_DIR", str(tmp_path))
    current = datetime(2026, 9, 1, 15, 0, tzinfo=timezone.utc)

    def sender(*_args, **_kwargs):
        raise requests.Timeout("mock timeout")

    with pytest.raises(requests.Timeout, match="mock timeout"):
        send_alpha_vantage_request(
            function_name="OVERVIEW",
            params={"apikey": "placeholder"},
            sender=sender,
            now=current,
        )

    assert alpha_vantage_quota_status(now=current)["rolling_24h_calls"] == 1


def test_price_function_is_rejected_before_ledger_or_sender(tmp_path, monkeypatch) -> None:
    monkeypatch.setenv("TRADINGAGENTS_STATE_DIR", str(tmp_path))
    sent = False

    def sender(*_args, **_kwargs):
        nonlocal sent
        sent = True
        return FakeResponse({"ok": True})

    with pytest.raises(ValueError, match="outside the non-price boundary"):
        send_alpha_vantage_request(
            function_name="TIME_SERIES_DAILY",
            params={"function": "OVERVIEW", "apikey": "placeholder"},
            sender=sender,
        )

    assert sent is False
    assert not alpha_vantage_ledger_path().exists()


def test_checked_function_overwrites_conflicting_request_parameter(
    tmp_path, monkeypatch
) -> None:
    monkeypatch.setenv("TRADINGAGENTS_STATE_DIR", str(tmp_path))
    captured = {}

    def sender(*_args, **kwargs):
        captured.update(kwargs)
        return FakeResponse({"ok": True})

    send_alpha_vantage_request(
        function_name="overview",
        params={"function": "TIME_SERIES_DAILY", "apikey": "placeholder"},
        sender=sender,
    )

    assert captured["params"]["function"] == "OVERVIEW"


def test_threaded_mock_sends_append_complete_json_lines(tmp_path, monkeypatch) -> None:
    monkeypatch.setenv("TRADINGAGENTS_STATE_DIR", str(tmp_path))
    current = datetime(2026, 9, 1, 16, 0, tzinfo=timezone.utc)

    def invoke(index: int) -> None:
        send_alpha_vantage_request(
            function_name="OVERVIEW",
            params={"apikey": "placeholder"},
            sender=lambda *_args, **_kwargs: FakeResponse({"ok": True}),
            now=current + timedelta(microseconds=index),
        )

    with ThreadPoolExecutor(max_workers=8) as executor:
        list(executor.map(invoke, range(32)))

    lines = alpha_vantage_ledger_path().read_text(encoding="utf-8").splitlines()
    assert len(lines) == 32
    assert all(json.loads(line)["kind"] == "send" for line in lines)
    assert alpha_vantage_quota_status(now=current + timedelta(seconds=1))[
        "rolling_24h_calls"
    ] == 32


def test_fastapi_quota_endpoint_returns_exact_five_fields(tmp_path, monkeypatch) -> None:
    monkeypatch.setenv("TRADINGAGENTS_STATE_DIR", str(tmp_path))
    payload = TestClient(app_module.app).get("/api/alpha-vantage/quota").json()

    assert payload == {
        "et_day_calls": 0,
        "rolling_24h_calls": 0,
        "rate_limit_detected_at": None,
        "estimated_remaining": 25,
        "authoritative": False,
    }
