"""Shared scope → tasks → panels → bundle lifecycle; providers supply content."""
from __future__ import annotations

from collections.abc import Callable
from typing import Any

from ..storage import load_latest_bundle
from .adapters.dart_fiscal_periods import fiscal_context_from_text
from .adapters.statement_history import build_growth_change_markdown
from .common import (
    NON_BLOCKING_AUX_TASKS,
    build_source_descriptor,
    derive_aggregate_status,
    derive_group_status,
)

SCOPE_GROUPS = {
    "bundle": {"overview", "news", "community", "official", "financials", "reports", "market"},
    "company_overview": {"overview"},
    "headlines": {"news"},
    "community": {"community"},
    "official": {"official"},
    "financials": {"financials"},
    "reports": {"reports"},
    "market": {"market"},
    "sentiment": {"news", "community", "official"},
    "news": {"news", "official", "reports"},
    "fundamentals": {"overview", "financials", "official", "reports"},
    "info": {"overview", "financials", "official", "reports"},
}


def resolve_scope_groups(scope: str) -> set[str]:
    return set(SCOPE_GROUPS.get(scope, SCOPE_GROUPS["bundle"]))


def build_bundle_status(*, included_groups, task_errors, group_blocks, group_tasks):
    source_status = {
        group: derive_group_status(blocks, had_error=bool(group_tasks[group] & task_errors.keys()))
        for group, blocks in group_blocks.items()
    }
    statuses = [source_status[group] for group in included_groups if group in source_status]
    return derive_aggregate_status(statuses or [source_status["overview"]]), source_status


def build_panel_sources(*, generated_at, cache_ttl_seconds, sources):
    return {
        kind: [
            build_source_descriptor(
                name, block, reliability_tier=reliability, noise_level=noise,
                market_relevance=relevance, last_refresh_at=generated_at,
                cache_ttl_seconds=cache_ttl_seconds,
            ) for name, block, reliability, noise, relevance in entries
        ] for kind, entries in sources.items()
    }


_PANEL_SPECS = (
    ("company_overview", "종목 개요", "overview"),
    ("financials", "재무제표", "financials"),
    ("broker_reports", "", "reports"),
    ("official_filings", "", "official"),
    ("headlines", "헤드라인", "news"),
    ("community", "커뮤니티", "community"),
)


def build_context_bundle(
    ticker: str, analysis_date: str, *, market: str, scope: str,
    normalized_ticker: str, company_query: str, group_tasks: dict[str, set[str]],
    get_settings_fn: Callable, now_iso_fn: Callable, seven_days_back_fn: Callable,
    resolve_scope_groups_fn: Callable, get_scope_profile_fn: Callable,
    prepare_tasks_fn: Callable, prepare_content_fn: Callable,
    run_named_tasks_fn: Callable, max_workers: int, build_panel_fn: Callable,
    build_statement_history_groups_fn: Callable,
) -> dict[str, Any]:
    settings = get_settings_fn()
    generated_at = now_iso_fn()
    included_groups = resolve_scope_groups_fn(scope)
    enabled_tasks = {task for group in included_groups for task in group_tasks[group]}
    task_results, task_errors, timings = run_named_tasks_fn(
        prepare_tasks_fn(enabled_tasks, get_scope_profile_fn(scope), seven_days_back_fn(analysis_date)),
        max_workers=min(max(len(enabled_tasks), 1), max_workers),
    )
    fiscal_kwargs = {}
    if market == "kr" and "financials" in included_groups:
        overview_text = str(task_results.get("company_overview") or "")
        financial_text = str(task_results.get("financial_statements") or "")
        context = fiscal_context_from_text(overview_text, financial_text)
        if not context["fiscal_end_month"]:
            # 별도로 이미 받은 회사개요 캐시만 재사용한다. 공시 요청을 더 하지 않는다.
            cached = load_latest_bundle(market, normalized_ticker, settings.bundle_ttl_seconds, scope="company_overview")
            cached_overview = ((cached or {}).get("panels") or {}).get("company_overview") or {}
            context = fiscal_context_from_text(str(cached_overview.get("markdown") or ""), financial_text)
        if context["fiscal_end_month"] or context["reports"]:
            fiscal_kwargs["fiscal_context"] = context
    history = (
        build_statement_history_groups_fn(normalized_ticker, curr_date=analysis_date, market=market, **fiscal_kwargs)
        if "financials" in included_groups else []
    )
    content = prepare_content_fn(
        settings=settings, generated_at=generated_at, included_groups=included_groups,
        task_results=task_results, task_errors=task_errors,
        blocking_task_errors={k: v for k, v in task_errors.items() if k not in NON_BLOCKING_AUX_TASKS},
        growth_change_blocks=build_growth_change_markdown(history),
    )
    blocks = content.pop("panel_blocks")
    titles = content.pop("panel_titles")
    sources = content.pop("panel_sources")
    panels = {
        kind: build_panel_fn(
            titles.get(kind, title), blocks[kind], kind=kind,
            status=content["source_status"][status_key], sources=sources[kind],
        ) for kind, title, status_key in _PANEL_SPECS
    }
    if isinstance(panels["financials"].get("meta"), dict):
        panels["financials"]["meta"]["statement_history_groups"] = history
    enrich_reports = content.pop("enrich_reports_fn")
    panels["broker_reports"] = enrich_reports(panels["broker_reports"], panels["company_overview"])
    overview = {
        "requested_ticker": ticker, "normalized_ticker": normalized_ticker,
        "company_query": company_query, **content.pop("overview"),
    }
    return {
        **content, "scope": scope, "market": market, "ticker": ticker,
        "requested_ticker": ticker, "normalized_ticker": normalized_ticker,
        "company_query": company_query, "analysis_date": analysis_date,
        "generated_at": generated_at, "cache_ttl_seconds": settings.bundle_ttl_seconds,
        "overview": overview, "source_timings_ms": timings,
        "warnings": [f"{name} source failed: {exc}" for name, exc in sorted(task_errors.items())],
        "panels": panels,
    }
