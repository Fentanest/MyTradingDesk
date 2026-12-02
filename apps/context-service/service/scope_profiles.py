from __future__ import annotations

import os
from dataclasses import dataclass, fields, replace
from typing import Any, get_args, get_origin

from .providers.context_scope_presets import (
    KR_SCOPE_PROFILE_PRESETS,
    US_SCOPE_PROFILE_PRESETS,
)


def _parse_bool(raw: str) -> bool:
    lowered = raw.strip().lower()
    if lowered in {"1", "true", "yes", "on"}:
        return True
    if lowered in {"0", "false", "no", "off"}:
        return False
    raise ValueError(f"Unsupported boolean literal: {raw}")


def parse_nonnegative_int(raw: str | None, default: int) -> int:
    try:
        return max(0, int(raw)) if raw is not None else default
    except ValueError:
        return default


def _parse_env_value(raw: str, annotation: Any, current: Any) -> Any:
    if current is not None:
        if isinstance(current, bool):
            return _parse_bool(raw)
        if isinstance(current, int) and not isinstance(current, bool):
            return int(raw)
        if isinstance(current, float):
            return float(raw)
        if isinstance(current, str):
            return raw

    origin = get_origin(annotation)
    args = [arg for arg in get_args(annotation) if arg is not type(None)]
    target = args[0] if args else annotation
    if target is bool:
        return _parse_bool(raw)
    if target is int:
        return int(raw)
    if target is float:
        return float(raw)
    if target is str:
        return raw
    if origin is None and annotation in {bool, int, float, str}:
        if annotation is bool:
            return _parse_bool(raw)
        return annotation(raw)
    return raw


def _apply_profile_env_overrides(prefix: str, profile: Any) -> Any:
    overrides: dict[str, Any] = {}
    for field in fields(profile):
        env_key = f"{prefix}_{field.name.upper()}"
        raw = os.getenv(env_key)
        if raw in (None, ""):
            continue
        current = getattr(profile, field.name)
        if field.name in {"reddit_look_back_days", "stocktwits_look_back_days"}:
            overrides[field.name] = parse_nonnegative_int(raw, current)
        else:
            overrides[field.name] = _parse_env_value(raw, field.type, current)
    if not overrides:
        return profile
    return replace(profile, **overrides)


def _resolve_scope_profile(
    scope: str,
    *,
    bundle_profile: Any,
    panel_profile: Any,
    bundle_prefix: str,
    panel_prefix: str,
) -> Any:
    if scope == "bundle":
        return _apply_profile_env_overrides(bundle_prefix, bundle_profile)
    return _apply_profile_env_overrides(panel_prefix, panel_profile)


@dataclass(frozen=True)
class KrContextScopeProfile:
    domestic_news_limit: int
    # 해외 와이어는 헤드라인 + 한 줄 요약뿐이라(본문 페치 없음) 국내 매체보다
    # 항목당 비용이 훨씬 싸다. 게다가 야후는 티커 관련도 순으로 정렬해 주지 않아
    # 앞자리를 일반 시황 랩업이 차지한다 — 창을 좁게 잡으면 정작 종목을 직접
    # 다루는 기사가 잘려 나간다.
    global_wire_limit: int
    domestic_news_body_limit: int
    domestic_news_list_timeout_seconds: float
    discussion_limit: int
    thinkpool_discussion_detail_limit: int
    toss_limit: int
    toss_total_budget_seconds: float | None
    toss_step_timeout_seconds: float | None
    toss_allow_public_html_fallback: bool
    toss_defer_comment_feed: bool
    toss_defer_metadata_lookup: bool
    toss_resolve_company_query: bool
    thinkpool_headline_limit: int
    thinkpool_module_limit: int
    thinkpool_include_modules: bool
    broker_report_limit: int
    broker_pdf_excerpt_limit: int
    market_snapshot_candidate_limit: int | None
    market_snapshot_timeout_seconds: float
    # `market_microstructure`는 내부 fan-out 전체 예산을 직접 집행한다. yfinance가
    # 요청 timeout을 노출하지 않으므로 상위 task future에만 timeout을 거는 것으로는
    # `ThreadPoolExecutor.__exit__(wait=True)` 대기를 끊을 수 없다.
    market_microstructure_timeout_seconds: float
    policy_limit_per_source: int
    policy_include_ecos: bool
    policy_include_motie: bool
    policy_source_timeout_seconds: float
    policy_allow_secondary_urls: bool
    us_macro_linkage_look_back_days: int
    us_macro_linkage_rolling_window: int
    us_macro_linkage_max_rows: int
    us_macro_linkage_timeout_seconds: float
    insider_include_major_shareholders: bool
    insider_max_items: int
    insider_activity_timeout_seconds: float
    report_body_max_headings: int
    report_body_max_paragraphs: int
    note_sections_max_sections: int
    note_sections_max_paragraphs: int
    earnings_call_include_fallback_body: bool
    earnings_call_max_headings: int
    earnings_call_max_paragraphs: int


KR_BUNDLE_SCOPE_PROFILE = KrContextScopeProfile(**KR_SCOPE_PROFILE_PRESETS["bundle"])


KR_PANEL_SCOPE_PROFILE = KrContextScopeProfile(**KR_SCOPE_PROFILE_PRESETS["panel"])


def get_kr_context_scope_profile(scope: str) -> KrContextScopeProfile:
    return _resolve_scope_profile(
        scope,
        bundle_profile=KR_BUNDLE_SCOPE_PROFILE,
        panel_profile=KR_PANEL_SCOPE_PROFILE,
        bundle_prefix="CONTEXT_SERVICE_KR_BUNDLE",
        panel_prefix="CONTEXT_SERVICE_KR_PANEL",
    )


@dataclass(frozen=True)
class UsContextScopeProfile:
    company_news_limit: int
    global_news_limit: int
    global_news_look_back_days: int
    stocktwits_look_back_days: int
    stocktwits_limit: int
    stocktwits_timeout_seconds: float
    reddit_look_back_days: int
    reddit_limit_per_sub: int
    reddit_timeout_seconds: float
    reddit_inter_request_delay: float
    financial_statement_max_lines_per_section: int
    official_filing_max_headings: int
    official_filing_max_paragraphs: int
    official_note_max_sections: int
    official_note_max_paragraphs: int
    broker_report_limit: int
    fundamentals_max_fields: int
    market_microstructure_options_expiries_limit: int


US_BUNDLE_SCOPE_PROFILE = UsContextScopeProfile(**US_SCOPE_PROFILE_PRESETS["bundle"])


US_PANEL_SCOPE_PROFILE = UsContextScopeProfile(**US_SCOPE_PROFILE_PRESETS["panel"])


def get_us_context_scope_profile(scope: str) -> UsContextScopeProfile:
    return _resolve_scope_profile(
        scope,
        bundle_profile=US_BUNDLE_SCOPE_PROFILE,
        panel_profile=US_PANEL_SCOPE_PROFILE,
        bundle_prefix="CONTEXT_SERVICE_US_BUNDLE",
        panel_prefix="CONTEXT_SERVICE_US_PANEL",
    )
