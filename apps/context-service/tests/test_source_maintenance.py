from __future__ import annotations

from threading import Event, Thread
import time
from types import SimpleNamespace

import pytest
from fastapi.testclient import TestClient

from service.app import create_app
from service.providers.common import run_named_tasks
from service.providers.us_task_registry import build_us_named_tasks
from service.providers.adapters import us_sec
import service.app as context_app
from service.source_maintenance import (
    SourceMaintenanceBlocked,
    SourceMaintenanceManager,
)


def test_lease_blocks_new_builds_drains_and_allows_exactly_one_tagged_probe() -> None:
    manager = SourceMaintenanceManager()
    entered = Event()
    release = Event()

    def active_build() -> None:
        with manager.build("panel:bundle"):
            entered.set()
            release.wait(2)

    worker = Thread(target=active_build)
    worker.start()
    assert entered.wait(1)

    result: dict[str, object] = {}

    def begin_lease() -> None:
        result.update(manager.begin("sec", "test", 2))

    starter = Thread(target=begin_lease)
    starter.start()
    time.sleep(0.02)
    assert manager.status()["active"] is True
    assert manager.registration_allowed() is False
    with pytest.raises(SourceMaintenanceBlocked):
        with manager.build("ordinary"):
            pass

    release.set()
    worker.join(1)
    starter.join(1)
    assert result["drained"] is True
    token = str(result["lease_token"])

    with manager.build("financials_probe", token):
        allowed, origin = manager.outbound_allowed("sec")
        assert allowed is True
        assert origin.startswith("maintenance_probe:")
        assert origin.endswith(":financials_probe")
    with pytest.raises(SourceMaintenanceBlocked):
        with manager.build("second_probe", token):
            pass

    released = manager.end(token)
    assert released["probe_build_started"] is True
    assert manager.status() == {"active": False, "active_build_count": 0, "active_builds": []}


def test_sec_adapter_marks_maintenance_rejection_as_skipped(monkeypatch) -> None:
    manager = SourceMaintenanceManager()
    lease = manager.begin("sec", "test", 0)
    events: list[dict[str, object]] = []
    monkeypatch.setattr(us_sec, "source_maintenance", manager)
    monkeypatch.setattr(
        us_sec,
        "_record_sec_outbound",
        lambda url, **kwargs: events.append({"url": url, **kwargs}),
    )
    monkeypatch.setattr(
        us_sec,
        "_sec_http_get",
        lambda *args, **kwargs: (_ for _ in ()).throw(AssertionError("network must be blocked")),
    )

    with pytest.raises(SourceMaintenanceBlocked):
        us_sec._request("https://www.sec.gov/files/company_tickers.json")

    assert events == [
        {
            "url": "https://www.sec.gov/files/company_tickers.json",
            "outcome": "skipped",
            "origin": "direct",
            "result": "maintenance_cache_only",
        }
    ]
    manager.end(str(lease["lease_token"]))


def test_tagged_probe_context_reaches_provider_thread_pool() -> None:
    manager = SourceMaintenanceManager()
    lease = manager.begin("sec", "test", 0)
    token = str(lease["lease_token"])

    def observe_probe_context() -> str:
        allowed, origin = manager.outbound_allowed("sec")
        return f"{allowed}:{origin}"

    with manager.build("financials_probe", token):
        results, errors, _ = run_named_tasks(
            {"financial_statements": observe_probe_context}
        )

    assert errors == {}
    assert results["financial_statements"].startswith("True:maintenance_probe:")
    assert results["financial_statements"].endswith(":financials_probe")
    manager.end(token)


def test_tagged_probe_reaches_real_registry_pool_and_sec_adapter(monkeypatch, tmp_path) -> None:
    manager = SourceMaintenanceManager()
    token = str(manager.begin("sec", "test", 0)["lease_token"])
    transport_calls: list[str] = []
    audit_events: list[dict[str, object]] = []

    class Response:
        status_code = 200

        def __init__(self, payload):
            self._payload = payload
            self.text = "{}"

        def json(self):
            return self._payload

        def raise_for_status(self):
            return None

    monkeypatch.setenv("SEC_API_USER_AGENT", "mytradingdesk test-contact@example.com")
    monkeypatch.setattr(us_sec, "source_maintenance", manager)
    monkeypatch.setattr(us_sec, "_SEC_REQUEST_MIN_INTERVAL_SECONDS", 0.0)
    monkeypatch.setattr(us_sec, "_SEC_TICKER_MAP_MIN_ENTRIES", 2)
    monkeypatch.setattr(us_sec, "_cache_path", lambda: tmp_path / "company_tickers.json")
    monkeypatch.setattr(
        us_sec,
        "_companyfacts_cache_path",
        lambda cik: tmp_path / f"CIK{cik}.json",
    )
    monkeypatch.setattr(
        us_sec,
        "_submissions_cache_path",
        lambda cik: tmp_path / f"SUB{cik}.json",
    )
    monkeypatch.setattr(
        us_sec,
        "_record_sec_outbound",
        lambda url, **kwargs: audit_events.append({"url": url, **kwargs}),
    )
    def fake_get(url, **kwargs):
        transport_calls.append(url)
        if "company_tickers" in url:
            return Response(
                {
                    "0": {"ticker": "MSFT", "title": "Microsoft", "cik_str": 1234},
                    "1": {"ticker": "NVDA", "title": "Nvidia", "cik_str": 5678},
                }
            )
        if "/submissions/" in url:
            return Response(
                {
                    "filings": {
                        "recent": {
                            "accessionNumber": ["0001-01-01"],
                            "form": ["10-Q"],
                            "filingDate": ["2026-08-01"],
                            "reportDate": ["2026-06-30"],
                            "primaryDocument": ["report.htm"],
                        }
                    }
                }
            )
        return Response(
            {
                "cik": 1234,
                "facts": {"us-gaap": {"Assets": {"units": {"USD": []}}}},
            }
        )

    monkeypatch.setattr(us_sec, "_sec_http_get", fake_get)

    def tasks_for(ticker: str):
        disabled = lambda *args, **kwargs: "disabled"
        return build_us_named_tasks(
            enabled_tasks={"financial_statements"},
            ticker=ticker,
            start_date="2026-08-01",
            analysis_date="2026-08-26",
            profile=SimpleNamespace(financial_statement_max_lines_per_section=12),
            get_company_news_fn=disabled,
            get_global_news_yfinance_fn=disabled,
            fetch_stocktwits_messages_fn=disabled,
            fetch_reddit_posts_fn=disabled,
            get_us_financial_statements_block_fn=us_sec.get_financial_statement_details_sec,
            get_official_filing_body_fn=disabled,
            get_official_note_sections_fn=disabled,
            get_broker_reports_fn=disabled,
            fetch_us_macro_regime_fn=disabled,
            fetch_us_insider_activity_fn=disabled,
            fetch_us_alt_data_fn=disabled,
            fetch_prediction_markets_fn=disabled,
            fetch_rate_expectations_fn=disabled,
            get_fundamentals_fn=disabled,
            get_market_microstructure_overview_fn=disabled,
            get_technical_indicators_fn=disabled,
        )

    try:
        with manager.build("financials_probe", token):
            results, errors, _ = run_named_tasks(tasks_for("MSFT"))
        assert errors == {}
        assert "financial_statements" in results
        assert len(transport_calls) == 3
        assert manager.probe_endpoint_sequence() == [
            "ticker_map",
            "submissions",
            "companyfacts",
        ]
        assert audit_events[-1]["outcome"] == "sent"
        assert str(audit_events[-1]["origin"]).startswith("maintenance_probe:")
        assert str(audit_events[-1]["origin"]).endswith(":financials_probe")

        blocked_results, blocked_errors, _ = run_named_tasks(tasks_for("NVDA"))
        assert blocked_errors == {}
        assert "financial_statements" in blocked_results
        assert len(transport_calls) == 3
        assert audit_events[-1]["outcome"] == "skipped"
        assert audit_events[-1]["result"] == "maintenance_cache_only"
    finally:
        manager.end(token)


def test_probe_completion_requires_active_matching_drained_lease() -> None:
    manager = SourceMaintenanceManager()
    lease = manager.begin("sec", "test", 0)
    token = str(lease["lease_token"])

    assert manager.probe_completion_allowed("sec", token) is False
    with manager.build("financials_probe", token):
        assert manager.probe_completion_allowed("sec", token) is False
    assert manager.probe_completion_allowed("sec", "wrong") is False
    assert manager.probe_completion_allowed("cftc", token) is False
    assert manager.probe_completion_allowed("sec", token) is True

    manager.end(token)
    assert manager.probe_completion_allowed("sec", token) is False


def test_probe_rejects_archives_and_wrong_endpoint_order_before_transport() -> None:
    manager = SourceMaintenanceManager()
    token = str(manager.begin("sec", "test", 0)["lease_token"])
    try:
        with manager.build("financials_probe", token):
            manager.authorize_probe_endpoint("sec", "ticker_map")
            with pytest.raises(SourceMaintenanceBlocked, match="expected=submissions"):
                manager.authorize_probe_endpoint("sec", "archives")
        assert manager.probe_endpoint_sequence() == ["ticker_map"]
    finally:
        manager.end(token)


def test_public_financials_route_cannot_open_recovery_with_lease_header(
    monkeypatch,
) -> None:
    class FinishedProbe:
        def probe_completion_allowed(self, source, token):
            return source == "sec" and token == "valid-lease"

    panel = {
        "source_status": {"financials": "ok"},
        "statement_groups": [{"id": "income"}],
        "statement_history_groups": [{"id": "income_annual"}],
        "markdown": "## Official SEC XBRL detailed financial statements",
        "bundle_status": "ok",
        "stale_reason": None,
    }
    opened: list[bool] = []
    monkeypatch.setattr(context_app, "source_maintenance", FinishedProbe())
    monkeypatch.setattr(
        context_app,
        "_panel_response_for_scope",
        lambda *args, **kwargs: dict(panel),
    )
    monkeypatch.setattr(
        context_app,
        "mark_sec_recovery_probe_succeeded",
        lambda: (opened.append(True), True)[1],
    )
    client = TestClient(create_app())

    response = client.get(
        "/api/context/us/MSFT/financials",
        params={"analysis_date": "2026-08-27", "force_refresh": "true"},
        headers={"X-Source-Maintenance-Lease": "valid-lease"},
    )
    assert response.status_code == 200
    assert opened == []

    panel["bundle_status"] = "stale"
    panel["stale_reason"] = "upstream unavailable"
    response = client.get(
        "/api/context/us/MSFT/financials",
        params={"analysis_date": "2026-08-27", "force_refresh": "true"},
        headers={"X-Source-Maintenance-Lease": "valid-lease"},
    )
    assert response.status_code == 200
    assert opened == []


def test_lease_drain_timeout_is_fail_closed() -> None:
    manager = SourceMaintenanceManager()
    entered = Event()
    release = Event()

    def active_build() -> None:
        with manager.build("panel:bundle"):
            entered.set()
            release.wait(1)

    worker = Thread(target=active_build)
    worker.start()
    assert entered.wait(1)

    with pytest.raises(SourceMaintenanceBlocked, match="drain timed out"):
        manager.begin("sec", "test", 0)
    assert manager.status()["active"] is False

    release.set()
    worker.join(1)


def test_panel_maintenance_block_is_controlled_409(monkeypatch) -> None:
    monkeypatch.setattr(
        context_app,
        "_load_or_build_bundle",
        lambda *args, **kwargs: (_ for _ in ()).throw(
            SourceMaintenanceBlocked("maintenance cache-only")
        ),
    )

    response = TestClient(create_app()).get(
        "/api/context/us/NVDA/financials",
        params={"analysis_date": "2026-08-26", "force_refresh": "true"},
    )

    assert response.status_code == 409
    assert response.json() == {
        "code": "conflict",
        "message": "maintenance cache-only",
        "details": {
            "status": "unavailable",
            "reason": "source_maintenance",
            "detail": "maintenance cache-only",
        },
    }


@pytest.mark.parametrize(
    ("method", "path"),
    (
        ("get", "/api/context/us/NVDA/bundle"),
        ("post", "/api/context/us/NVDA/refresh"),
    ),
)
def test_bundle_routes_preserve_maintenance_409(monkeypatch, method, path) -> None:
    monkeypatch.setattr(
        context_app,
        "_load_or_build_bundle",
        lambda *args, **kwargs: (_ for _ in ()).throw(
            SourceMaintenanceBlocked("maintenance cache-only")
        ),
    )

    response = getattr(TestClient(create_app()), method)(
        path,
        params={"analysis_date": "2026-08-26"},
    )

    assert response.status_code == 409
    assert response.json() == {
        "code": "conflict",
        "message": "maintenance cache-only",
        "details": {
            "status": "unavailable",
            "reason": "source_maintenance",
            "detail": "maintenance cache-only",
        },
    }
