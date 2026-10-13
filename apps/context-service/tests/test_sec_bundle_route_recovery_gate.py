"""TradingAgents 일반 bundle 전 구간이 통제 probe를 훔치지 않는 회귀."""

from __future__ import annotations

from datetime import datetime, timedelta, timezone
import json
from pathlib import Path
from types import SimpleNamespace

from fastapi.testclient import TestClient

from service.app import create_app
from service.providers import us as us_provider
from service.providers.adapters import us_sec
from us_bundle_contract_test_support import install_us_bundle_contract_fakes


def _write_blocked_anchor(root: Path) -> None:
    diagnostics = root / "diagnostics"
    diagnostics.mkdir(parents=True, exist_ok=True)
    (diagnostics / "sec-outbound-state.json").write_text(
        json.dumps(
            {
                "record_type": "sec_outbound_anchor",
                "eligible_for_cooldown": True,
                "last_sent_at_utc": (
                    datetime.now(timezone.utc) - timedelta(days=2)
                ).isoformat(),
                "origin": "route:bundle:bundle:consumer=tradingagents",
                "host": "www.sec.gov",
                "endpoint_class": "ticker_map",
                "status_code": 403,
                "result": "http_error",
                "recovery_probe_required": True,
                "active_probe_origin": None,
            }
        ),
        encoding="utf-8",
    )


def test_one_hundred_tradingagents_bundle_routes_emit_zero_mock_sec_sends(
    monkeypatch,
    tmp_path: Path,
):
    _write_blocked_anchor(tmp_path)
    monkeypatch.setenv("SEC_API_USER_AGENT", "mytradingdesk test-contact@example.com")
    monkeypatch.setattr(us_sec, "get_settings", lambda: SimpleNamespace(data_root=str(tmp_path)))
    network_sends: list[str] = []
    monkeypatch.setattr(
        us_sec,
        "_sec_http_get",
        lambda url, **kwargs: network_sends.append(url),
    )

    actual_financials = us_provider.get_financial_statement_details_sec
    install_us_bundle_contract_fakes(monkeypatch)
    # 일반 bundle builder의 financials task 하나만 실제 SEC adapter 경계를 지난다.
    monkeypatch.setattr(
        us_provider,
        "get_financial_statement_details_sec",
        actual_financials,
    )
    client = TestClient(create_app())
    for index in range(100):
        response = client.get(
            "/api/context/us/MSFT/bundle",
            params={
                "analysis_date": "2026-08-27",
                "force_refresh": "true",
                "scope": "bundle",
                "consumer": "tradingagents",
                # ticker가 같아도 모든 요청이 route→builder를 실제로 지난다.
                "max_staleness_seconds": 0,
            },
        )
        assert response.status_code == 200, (index, response.text)
        recovery = response.json()["source_recovery"]["sec"]
        assert recovery["recovery_required"] is True
        assert recovery["status"] == "unavailable"

    assert network_sends == []
    audit = [
        json.loads(line)
        for line in (tmp_path / "diagnostics" / "sec-outbound-audit.jsonl")
        .read_text(encoding="utf-8")
        .splitlines()
    ]
    assert len(audit) == 100
    assert {item["outcome"] for item in audit} == {"skipped"}
    assert {item["result"] for item in audit} == {"recovery_probe_required"}
    assert {
        item["origin"] for item in audit
    } == {"route:bundle:bundle:consumer=tradingagents"}
