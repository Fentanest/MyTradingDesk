from __future__ import annotations

from contextlib import contextmanager
from contextvars import ContextVar
from types import SimpleNamespace

from fastapi.testclient import TestClient
import pytest

import service.app as context_app


class _ProbeManager:
    def __init__(self) -> None:
        self.ended = False
        self.builds = []

    def status(self):
        return {"active": False, "active_build_count": 0, "active_builds": []}

    def begin(self, source, origin, timeout):
        assert (source, origin, timeout) == ("sec", "operator-one-shot", 30)
        return {"lease_token": "internal-only", "drained": True}

    def probe_endpoint_sequence(self):
        return ["ticker_map", "submissions", "companyfacts"]

    @contextmanager
    def build(self, origin, token):
        assert token == "internal-only"
        self.builds.append((origin, token))
        yield

    def probe_completion_allowed(self, source, token):
        return source == "sec" and token == "internal-only"

    def end(self, token):
        assert token == "internal-only"
        self.ended = True


class _DiagnosticProbeManager(_ProbeManager):
    def probe_endpoint_sequence(self):
        return ["ticker_map"]


def _successful_panel():
    return {
        "source_status": {"financials": "ok"},
        "statement_groups": [{"id": "income"}],
        "statement_history_groups": [{"id": "income_annual"}],
        "markdown": "## Official SEC financial statements",
    }


def test_bundle_deadline_worker_propagates_operator_context(monkeypatch):
    marker = ContextVar("sec_test_operator_context", default="missing")
    monkeypatch.setattr(
        context_app,
        "_tracked_build_bundle",
        lambda *_args: {"marker": marker.get()},
    )
    token = marker.set("http2-recovery")
    try:
        result = context_app._build_bundle_before_deadline(
            "us",
            "MSFT",
            "2026-08-28",
            "financials",
            timeout_seconds=1.0,
        )
    finally:
        marker.reset(token)

    assert result == {"marker": "http2-recovery"}


def test_create_app_refuses_to_start_when_sec_permissions_cannot_be_hardened(
    monkeypatch,
):
    monkeypatch.setattr(
        context_app,
        "harden_sec_recovery_file_permissions",
        lambda *_: (_ for _ in ()).throw(PermissionError("chmod denied")),
    )

    with pytest.raises(PermissionError, match="chmod denied"):
        context_app.create_app()


def test_source_maintenance_status_exposes_sec_rate_gate(monkeypatch):
    monkeypatch.setattr(
        context_app,
        "harden_sec_recovery_file_permissions",
        lambda *_: {"checked": [], "hardened": []},
    )
    monkeypatch.setattr(
        context_app,
        "sec_cooldown_anchor",
        lambda: {"recovery_probe_required": True, "ready": False},
    )
    monkeypatch.setattr(
        context_app,
        "sec_rate_gate_status",
        lambda: {
            "status": "blocked",
            "configured_min_interval_seconds": 1.1,
            "retry_after_seconds": 60.0,
        },
    )

    response = TestClient(context_app.create_app()).get(
        "/api/ops/source-maintenance/status"
    )

    assert response.status_code == 200
    payload = response.json()
    assert payload["sec_cooldown"]["recovery_probe_required"] is True
    assert payload["sec_rate_gate"] == {
        "status": "blocked",
        "configured_min_interval_seconds": 1.1,
        "retry_after_seconds": 60.0,
    }


def test_sec_recovery_endpoint_rejects_bad_auth_before_preflight(monkeypatch):
    monkeypatch.setenv("SEC_OPS_AUTH_REQUIRED", "true")
    monkeypatch.setenv("SEC_OPS_TOKEN", "correct-secret")
    monkeypatch.setenv("SEC_OPS_TOKEN_FILE", "/missing/test-secret")
    monkeypatch.setattr(
        context_app,
        "sec_recovery_preflight",
        lambda *_: (_ for _ in ()).throw(AssertionError("preflight must not run")),
    )
    response = TestClient(context_app.create_app()).post(
        "/api/ops/sec/recovery-probe",
        headers={"X-SEC-Ops-Token": "wrong"},
        json={
            "ticker": "MSFT",
            "scope": "financials",
            "force_refresh": True,
            "confirm_external_contact": True,
            "nonce": "nonce-123456789012",
            "expected_last_sent_at_utc": "2026-08-27T01:11:11.689708+00:00",
        },
    )
    assert response.status_code == 403


@pytest.mark.parametrize(
    "override",
    [
        {"ticker": "AAPL"},
        {"scope": "bundle"},
        {"force_refresh": False},
        {"confirm_external_contact": False},
    ],
)
def test_sec_recovery_shape_is_rejected_before_preflight(monkeypatch, override):
    monkeypatch.setenv("SEC_OPS_AUTH_REQUIRED", "true")
    monkeypatch.setenv("SEC_OPS_TOKEN", "correct-secret")
    monkeypatch.setenv("SEC_OPS_TOKEN_FILE", "/missing/test-secret")
    monkeypatch.setenv("SEC_RECOVERY_PROBE_TICKER", "MSFT")
    monkeypatch.setattr(
        context_app,
        "sec_recovery_preflight",
        lambda *_: (_ for _ in ()).throw(AssertionError("preflight must not run")),
    )
    payload = {
        "ticker": "MSFT",
        "scope": "financials",
        "force_refresh": True,
        "confirm_external_contact": True,
        "nonce": "nonce-123456789012",
        "expected_last_sent_at_utc": "2026-08-27T01:11:11.689708+00:00",
        **override,
    }
    response = TestClient(context_app.create_app()).post(
        "/api/ops/sec/recovery-probe",
        headers={"X-SEC-Ops-Token": "correct-secret"},
        json=payload,
    )
    assert response.status_code == 403


def test_sec_recovery_anchor_mismatch_stops_before_lease(monkeypatch):
    manager = _ProbeManager()
    monkeypatch.setenv("SEC_OPS_AUTH_REQUIRED", "false")
    monkeypatch.setattr(context_app, "source_maintenance", manager)
    monkeypatch.setattr(
        context_app,
        "sec_recovery_preflight",
        lambda *_: {"ok": False, "ready": False, "reason": "state_audit_expected_mismatch"},
    )
    response = TestClient(context_app.create_app()).post(
        "/api/ops/sec/recovery-probe",
        json={
            "ticker": "MSFT",
            "scope": "financials",
            "force_refresh": True,
            "confirm_external_contact": True,
            "nonce": "nonce-123456789012",
            "expected_last_sent_at_utc": "2026-08-27T01:11:11.689708+00:00",
        },
    )
    assert response.status_code == 409
    assert manager.ended is False


def test_sec_diagnostic_override_requires_anchor_bound_server_config(monkeypatch):
    manager = _DiagnosticProbeManager()
    monkeypatch.setenv("SEC_OPS_AUTH_REQUIRED", "false")
    monkeypatch.delenv("SEC_RECOVERY_DIAGNOSTIC_ANCHOR", raising=False)
    monkeypatch.setattr(context_app, "source_maintenance", manager)
    monkeypatch.setattr(
        context_app,
        "sec_recovery_preflight",
        lambda anchor: {"ok": True, "ready": False, "last_sent_at_utc": anchor},
    )
    response = TestClient(context_app.create_app()).post(
        "/api/ops/sec/recovery-probe",
        json={
            "ticker": "MSFT",
            "scope": "financials",
            "force_refresh": True,
            "confirm_external_contact": True,
            "nonce": "diagnostic-nonce-1234",
            "expected_last_sent_at_utc": "2026-08-28T02:29:02.874466+00:00",
            "diagnostic_only": True,
            "confirm_exact_url_browser_success": True,
        },
    )
    assert response.status_code == 409
    assert response.json()["details"]["stage"] == "time_gate"
    assert manager.ended is False


def test_sec_anchor_bound_diagnostic_sends_only_ticker_map_and_keeps_gate_locked(
    monkeypatch, tmp_path
):
    manager = _DiagnosticProbeManager()
    anchor = "2026-08-28T02:29:02.874466+00:00"
    monkeypatch.setenv("SEC_OPS_AUTH_REQUIRED", "false")
    monkeypatch.setenv("SEC_RECOVERY_DIAGNOSTIC_ANCHOR", anchor)
    monkeypatch.setattr(context_app, "source_maintenance", manager)
    monkeypatch.setattr(
        context_app,
        "sec_recovery_preflight",
        lambda value: {"ok": True, "ready": False, "last_sent_at_utc": value},
    )
    monkeypatch.setattr(
        context_app,
        "sec_recovery_artifact_status",
        lambda *_: {"ticker_map_valid": False},
    )
    def diagnose():
        assert manager.builds == [("financials_diagnostic", "internal-only")]
        return {
            "entries": 10_001,
            "valid": True,
            "aapl_cik_present": True,
            "msft_cik_present": True,
        }

    monkeypatch.setattr(context_app, "diagnose_company_ticker_map_request", diagnose)
    monkeypatch.setattr(
        context_app,
        "mark_sec_recovery_diagnostic_completed",
        lambda: True,
    )
    monkeypatch.setattr(
        context_app,
        "mark_sec_recovery_probe_succeeded",
        lambda: (_ for _ in ()).throw(
            AssertionError("diagnostic must not open normal SEC admission")
        ),
    )
    monkeypatch.setattr(
        context_app,
        "_panel_response_for_scope",
        lambda *a, **k: (_ for _ in ()).throw(
            AssertionError("diagnostic must not build a financial panel")
        ),
    )
    monkeypatch.setattr(
        context_app,
        "sec_cooldown_anchor",
        lambda: {"recovery_probe_required": True, "ready": False},
    )
    monkeypatch.setattr(context_app, "sec_recovery_file_evidence", lambda: {"ok": True})
    original_settings = context_app.get_settings()
    test_settings = {**vars(original_settings), "data_root": str(tmp_path)}
    monkeypatch.setattr(context_app, "get_settings", lambda: SimpleNamespace(**test_settings))

    response = TestClient(context_app.create_app()).post(
        "/api/ops/sec/recovery-probe",
        json={
            "ticker": "MSFT",
            "scope": "financials",
            "force_refresh": True,
            "confirm_external_contact": True,
            "nonce": "diagnostic-nonce-1234",
            "expected_last_sent_at_utc": anchor,
            "diagnostic_only": True,
            "confirm_exact_url_browser_success": True,
        },
    )

    assert response.status_code == 200, response.text
    payload = response.json()
    assert payload["status"] == "diagnostic_ok"
    assert payload["recovery_required"] is True
    assert payload["endpoint_sequence"] == ["ticker_map"]
    assert payload["stages"]["verdict"] == "diagnostic_passed"
    assert manager.ended is True


def test_sec_anchor_bound_edgar_client_shape_can_run_the_full_recovery_once(
    monkeypatch, tmp_path
):
    manager = _ProbeManager()
    anchor = "2026-08-28T03:19:19.651366+00:00"
    entered = []
    monkeypatch.setenv("SEC_OPS_AUTH_REQUIRED", "false")
    monkeypatch.setenv("SEC_RECOVERY_DIAGNOSTIC_ANCHOR", anchor)
    monkeypatch.setattr(context_app, "source_maintenance", manager)
    monkeypatch.setattr(
        context_app,
        "sec_recovery_preflight",
        lambda value: {"ok": True, "ready": False, "last_sent_at_utc": value},
    )
    artifacts_after = {
        "ticker_map_valid": True,
        "aapl_cik_present": True,
        "target_cik_present": True,
        "submissions_valid": True,
        "companyfacts_valid": True,
    }
    artifact_calls = 0

    def artifacts(_ticker):
        nonlocal artifact_calls
        artifact_calls += 1
        return {"ticker_map_valid": False} if artifact_calls == 1 else artifacts_after

    monkeypatch.setattr(context_app, "sec_recovery_artifact_status", artifacts)

    @contextmanager
    def recovery_override():
        entered.append(True)
        yield

    monkeypatch.setattr(context_app, "sec_recovery_cooldown_override", recovery_override)
    monkeypatch.setattr(context_app, "_panel_response_for_scope", lambda *a, **k: _successful_panel())
    monkeypatch.setattr(context_app, "mark_sec_recovery_probe_succeeded", lambda: True)
    monkeypatch.setattr(
        context_app,
        "sec_cooldown_anchor",
        lambda: {"recovery_probe_required": False, "ready": True},
    )
    monkeypatch.setattr(context_app, "sec_recovery_file_evidence", lambda: {"ok": True})
    original_settings = context_app.get_settings()
    test_settings = {**vars(original_settings), "data_root": str(tmp_path)}
    monkeypatch.setattr(context_app, "get_settings", lambda: SimpleNamespace(**test_settings))

    response = TestClient(context_app.create_app()).post(
        "/api/ops/sec/recovery-probe",
        json={
            "ticker": "MSFT",
            "scope": "financials",
            "force_refresh": True,
            "confirm_external_contact": True,
            "nonce": "http2-recovery-nonce-1234",
            "expected_last_sent_at_utc": anchor,
            "confirm_edgar_client_request_shape": True,
        },
    )

    assert response.status_code == 200, response.text
    payload = response.json()
    assert payload["status"] == "ok"
    assert payload["transport_override"] is True
    assert payload["transport_override_kind"] == "edgar_client_request_shape"
    assert payload["recovery_required"] is False
    assert entered == [True]
    assert manager.ended is True


def test_sec_edgar_client_shape_override_rejects_diagnostic_only(monkeypatch):
    monkeypatch.setenv("SEC_OPS_AUTH_REQUIRED", "false")
    response = TestClient(context_app.create_app()).post(
        "/api/ops/sec/recovery-probe",
        json={
            "ticker": "MSFT",
            "scope": "financials",
            "force_refresh": True,
            "confirm_external_contact": True,
            "nonce": "edgar-shape-nonce-1234",
            "expected_last_sent_at_utc": "2026-08-28T04:31:04.824050+00:00",
            "diagnostic_only": True,
            "confirm_exact_url_browser_success": True,
            "confirm_edgar_client_request_shape": True,
        },
    )

    assert response.status_code == 403
    assert "requires a full probe" in response.json()["details"]


def test_sec_anchor_bound_legacy_browser_tls_override_is_rejected(
    monkeypatch, tmp_path
):
    manager = _ProbeManager()
    anchor = "2026-08-28T04:51:09.310900+00:00"
    entered = []
    monkeypatch.setenv("SEC_OPS_AUTH_REQUIRED", "false")
    monkeypatch.setenv("SEC_RECOVERY_DIAGNOSTIC_ANCHOR", anchor)
    monkeypatch.setattr(context_app, "source_maintenance", manager)
    monkeypatch.setattr(
        context_app,
        "sec_recovery_preflight",
        lambda value: {"ok": True, "ready": False, "last_sent_at_utc": value},
    )
    artifacts_after = {
        "ticker_map_valid": True,
        "aapl_cik_present": True,
        "target_cik_present": True,
        "submissions_valid": True,
        "companyfacts_valid": True,
    }
    artifact_calls = 0

    def artifacts(_ticker):
        nonlocal artifact_calls
        artifact_calls += 1
        return {"ticker_map_valid": False} if artifact_calls == 1 else artifacts_after

    monkeypatch.setattr(context_app, "sec_recovery_artifact_status", artifacts)

    @contextmanager
    def recovery_override():
        entered.append(True)
        yield

    monkeypatch.setattr(context_app, "sec_recovery_cooldown_override", recovery_override)
    monkeypatch.setattr(context_app, "_panel_response_for_scope", lambda *a, **k: _successful_panel())
    monkeypatch.setattr(context_app, "mark_sec_recovery_probe_succeeded", lambda: True)
    monkeypatch.setattr(
        context_app,
        "sec_cooldown_anchor",
        lambda: {"recovery_probe_required": False, "ready": True},
    )
    monkeypatch.setattr(context_app, "sec_recovery_file_evidence", lambda: {"ok": True})
    original_settings = context_app.get_settings()
    test_settings = {**vars(original_settings), "data_root": str(tmp_path)}
    monkeypatch.setattr(context_app, "get_settings", lambda: SimpleNamespace(**test_settings))

    response = TestClient(context_app.create_app()).post(
        "/api/ops/sec/recovery-probe",
        json={
            "ticker": "MSFT",
            "scope": "financials",
            "force_refresh": True,
            "confirm_external_contact": True,
            "nonce": "browser-tls-declared-identity-nonce",
            "expected_last_sent_at_utc": anchor,
            "confirm_exact_url_browser_success": True,
            "confirm_browser_tls_declared_identity": True,
        },
    )

    assert response.status_code == 409, response.text
    assert "legacy SEC transport override is retired" in response.json()["details"]
    assert entered == []
    assert manager.ended is False


@pytest.mark.parametrize(
    "legacy_flag",
    [
        {"confirm_http2_transport_change": True},
        {"confirm_browser_tls_declared_identity": True},
    ],
)
def test_sec_legacy_transport_overrides_direct_to_edgar_client_shape(
    monkeypatch, legacy_flag
):
    monkeypatch.setenv("SEC_OPS_AUTH_REQUIRED", "false")
    response = TestClient(context_app.create_app()).post(
        "/api/ops/sec/recovery-probe",
        json={
            "ticker": "MSFT",
            "scope": "financials",
            "force_refresh": True,
            "confirm_external_contact": True,
            "nonce": "browser-tls-negative-nonce",
            "expected_last_sent_at_utc": "2026-08-28T04:51:09.310900+00:00",
            "confirm_exact_url_browser_success": True,
            **legacy_flag,
        },
    )

    assert response.status_code == 409
    assert "use confirm_edgar_client_request_shape" in response.json()["details"]


def test_sec_recovery_one_shot_returns_structured_success_and_cleans_lease(
    monkeypatch, tmp_path
):
    manager = _ProbeManager()
    monkeypatch.setenv("SEC_OPS_AUTH_REQUIRED", "true")
    monkeypatch.setenv("SEC_OPS_TOKEN", "correct-secret")
    monkeypatch.setenv("SEC_OPS_TOKEN_FILE", "/missing/test-secret")
    monkeypatch.setenv("SEC_RECOVERY_PROBE_TICKER", "MSFT")
    monkeypatch.setattr(context_app, "source_maintenance", manager)
    monkeypatch.setattr(
        context_app,
        "sec_recovery_preflight",
        lambda anchor: {"ok": True, "ready": True, "last_sent_at_utc": anchor},
    )
    calls = 0

    def artifacts(_ticker):
        nonlocal calls
        calls += 1
        if calls == 1:
            return {"ticker_map_valid": False}
        return {
            "ticker_map_valid": True,
            "aapl_cik_present": True,
            "target_cik_present": True,
            "submissions_valid": True,
            "companyfacts_valid": True,
        }

    monkeypatch.setattr(context_app, "sec_recovery_artifact_status", artifacts)
    monkeypatch.setattr(context_app, "_panel_response_for_scope", lambda *a, **k: _successful_panel())
    monkeypatch.setattr(context_app, "mark_sec_recovery_probe_succeeded", lambda: True)
    monkeypatch.setattr(context_app, "sec_cooldown_anchor", lambda: {"recovery_probe_required": False, "ready": True})
    original_settings = context_app.get_settings()
    test_settings = {**vars(original_settings), "data_root": str(tmp_path)}
    monkeypatch.setattr(context_app, "get_settings", lambda: SimpleNamespace(**test_settings))

    response = TestClient(context_app.create_app()).post(
        "/api/ops/sec/recovery-probe",
        headers={"X-SEC-Ops-Token": "correct-secret"},
        json={
            "ticker": "MSFT",
            "scope": "financials",
            "force_refresh": True,
            "confirm_external_contact": True,
            "nonce": "nonce-123456789012",
            "expected_last_sent_at_utc": "2026-08-27T01:11:11.689708+00:00",
        },
    )
    assert response.status_code == 200, response.text
    payload = response.json()
    assert payload["recovery_required"] is False
    assert payload["endpoint_sequence"] == ["ticker_map", "submissions", "companyfacts"]
    assert all(payload["success_keys"].values())
    assert "evidence_before" in payload
    assert "evidence_after" in payload
    assert manager.ended is True


def test_sec_recovery_nonce_is_durable_and_one_use(monkeypatch, tmp_path):
    monkeypatch.setattr(context_app, "get_settings", lambda: SimpleNamespace(data_root=str(tmp_path)))
    context_app._consume_sec_recovery_nonce("nonce-123456789012")
    with pytest.raises(context_app.HTTPException) as reused:
        context_app._consume_sec_recovery_nonce("nonce-123456789012")
    assert reused.value.status_code == 409
