"""Parameterized builders shared by context-service test support modules."""

from __future__ import annotations

from collections.abc import Iterable

from app_context_financial_statement_bundle_support import (
    build_fake_financial_statement_bundle,
)
from fastapi.testclient import TestClient
from kr_policy_test_support import patch_policy_sources
from kr_scope_noop_callable_support import noop_kr_scope_provider
from service.app import create_app
from service.providers import kr as kr_provider
from service.providers.adapters import kr_policy

KR_SCOPE_CONTENT_PROVIDER_NAMES = (
    "fetch_naver_finance_company_news",
    "fetch_global_wire_news",
    "fetch_kr_index_context",
    "fetch_naver_stock_discussion",
    "fetch_thinkpool_stock_discussion",
    "fetch_thinkpool_issue_news_report_snapshot",
    "fetch_toss_stock_community",
)

KR_SCOPE_REFERENCE_PROVIDER_NAMES = (
    "get_recent_disclosures_dart",
    "fetch_korean_policy_feeds",
    "fetch_us_kr_macro_linkage",
    "get_normalized_insider_activity_dart",
    "get_company_overview_dart",
    "get_industry_code_dart",
    "get_listing_info_krx",
    "get_financial_statement_details_dart",
    "get_recent_periodic_report_body_dart",
    "get_prioritized_note_sections_dart",
    "get_broker_reports",
    "get_earnings_call_transcript",
    "get_market_snapshot_krx",
    "get_market_microstructure_overview",
)


def request_api(
    method: str,
    path: str,
    *,
    params: dict | None = None,
    json_body: dict | None = None,
):
    client = TestClient(create_app())
    kwargs: dict = {}
    if params is not None:
        kwargs["params"] = params
    if json_body is not None:
        kwargs["json"] = json_body
    response = getattr(client, method)(path, **kwargs)
    assert response.status_code == 200
    return response


def fetch_api_response(
    method: str,
    path: str,
    *,
    params: dict | None = None,
    json_body: dict | None = None,
) -> dict:
    return request_api(method, path, params=params, json_body=json_body).json()


def build_bundle_loader(
    captured: list[tuple[str, str, str, bool, str]] | None = None,
    *,
    payload_factory,
    payload_kwargs: dict | None = None,
    record: bool = True,
):
    def fake_bundle(
        market: str,
        ticker: str,
        analysis_date: str,
        force_refresh: bool = False,
        scope: str = "bundle",
        build_origin: str = "test",
        max_staleness_seconds: int | None = None,
        register: bool = True,
        consumer: str | None = None,
    ):
        if record and captured is not None:
            captured.append((market, ticker, analysis_date, force_refresh, scope))
        return payload_factory(
            market=market,
            ticker=ticker,
            analysis_date=analysis_date,
            force_refresh=force_refresh,
            scope=scope,
            **(payload_kwargs or {}),
        )

    return fake_bundle


def build_financials_bundle_loader(
    *,
    source_timings_ms: dict,
    source_status: dict,
    panel_factory,
):
    def build_fake_financials_bundle(
        market: str,
        ticker: str,
        analysis_date: str,
        force_refresh: bool = False,
        scope: str = "bundle",
        build_origin: str = "test",
    ):
        assert market == "kr"
        assert ticker == "005930"
        assert analysis_date == "2026-05-23"
        assert scope == "financials"
        return build_fake_financial_statement_bundle(
            market=market,
            ticker=ticker,
            analysis_date=analysis_date,
            scope=scope,
            source_timings_ms=source_timings_ms,
            source_status=source_status,
            panel_payload=panel_factory(),
        )

    return build_fake_financials_bundle


def render_policy_feeds(monkeypatch, **include_flags) -> str:
    patch_policy_sources(monkeypatch)
    return kr_policy.fetch_korean_policy_feeds(
        "2026-05-23",
        limit_per_source=2,
        **include_flags,
    )


def patch_kr_scope_noops(
    monkeypatch,
    provider_names: Iterable[str],
    *,
    skip: Iterable[str] = (),
) -> None:
    skipped = set(skip)
    for name in provider_names:
        if name in skipped:
            continue
        monkeypatch.setattr(kr_provider, name, noop_kr_scope_provider)


def capture_call(captured: dict[str, dict], name: str, return_value: str = ""):
    def _inner(*args, **kwargs):
        captured[name] = {"args": args, "kwargs": kwargs}
        return return_value or f"{name} ok"

    return _inner
