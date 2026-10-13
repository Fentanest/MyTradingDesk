from __future__ import annotations

from fastapi.testclient import TestClient

from app_context_panel_scope_isolation_payload_support import (
    build_company_overview_bundle_payload,
)
from service.app import create_app


def test_panel_endpoint_does_not_broaden_scoped_request_to_full_bundle(monkeypatch):
    loaded_scopes: list[str] = []

    def fake_bundle(
        market: str,
        ticker: str,
        analysis_date: str,
        force_refresh: bool = False,
        scope: str = "bundle",
        build_origin: str = "test",
    ):
        loaded_scopes.append(scope)
        return build_company_overview_bundle_payload(market=market, scope=scope)

    monkeypatch.setattr("service.app._load_or_build_bundle", fake_bundle)
    response = TestClient(create_app()).get(
        "/api/context/kr/005930/company-overview",
        params={"analysis_date": "2026-05-23"},
    )

    assert response.status_code == 200
    assert loaded_scopes == ["company_overview"]
