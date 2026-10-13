"""Context HTTP application.

P4c 결론: 캔들 정본은 파일 candle store 하나이므로 parity가 끝난
``/api/cache/candles`` 호환 route는 제거했다. context bundle·profile·손익분기점
route는 별도 구조화 데이터 계약이라 함께 지우는 안을 기각했다.
Phase-3 상태는 owner-sanitized credential status와 server-fixed read-only
validation만 추가한다. 임의 provider URL과 브라우저 직결 mutation은 기각했다.
"""

from __future__ import annotations

import logging
import os
import re
import secrets
from concurrent.futures import ThreadPoolExecutor
from concurrent.futures import TimeoutError as FutureTimeoutError
from contextvars import copy_context
from copy import deepcopy
from dataclasses import dataclass
from datetime import datetime, timezone
from pathlib import Path
from time import monotonic, perf_counter, sleep, time
from typing import Any
from zoneinfo import ZoneInfo

from fastapi import FastAPI, Header, HTTPException, Query, Request
from fastapi.responses import JSONResponse
from pydantic import BaseModel, Field

from . import db
from .cache import bundle_cache
from .config import (
    get_kr_context_scope_profile,
    get_settings,
    get_us_context_scope_profile,
)
from .credential_observability import credential_status
from .http_errors import error_response, install_error_handlers
from .providers.adapters.kr_official import validate_opendart_credential
from .providers.adapters.statement_history import build_statement_history_groups
from .providers.adapters.us_cftc import get_cftc_weekly_positioning
from .providers.adapters.us_finnhub import validate_finnhub_credential
from .providers.adapters.us_sec import (
    diagnose_company_ticker_map_request,
    harden_sec_recovery_file_permissions,
    mark_sec_recovery_diagnostic_completed,
    mark_sec_recovery_probe_succeeded,
    sec_cooldown_anchor,
    sec_rate_gate_status,
    sec_recovery_artifact_status,
    sec_recovery_cooldown_override,
    sec_recovery_file_evidence,
    sec_recovery_preflight,
)
from .providers.common import normalize_bundle_contract, normalize_panel_contract
from .scheduler import BundleRefresher, get_refresher, set_refresher
from .source_maintenance import SourceMaintenanceBlocked, source_maintenance
from .storage import (
    append_bundle_build_history,
    load_cached_bundle,
    load_latest_bundle,
    load_recent_bundle_build_history,
    store_bundle,
)

logger = logging.getLogger(__name__)


class BundleBuildDeadlineExceeded(TimeoutError):
    """A fresh bundle build consumed its process-wide attempt budget."""


def _build_bundle_before_deadline(
    market: str,
    ticker: str,
    analysis_date: str,
    scope: str,
    *,
    timeout_seconds: float,
    build_origin: str = "internal:unspecified",
    maintenance_token: str | None = None,
) -> dict[str, Any]:
    """Run one build attempt with a real wall-clock return deadline.

    Python cannot kill an already-running worker thread. On timeout we therefore cancel
    work that has not started and detach the executor with `wait=False`; using a `with`
    block here would wait in `__exit__` and make the timeout a no-op. Provider-level
    request budgets bound the detached attempt's eventual lifetime.
    """
    executor = ThreadPoolExecutor(max_workers=1, thread_name_prefix="bundle-build-deadline")
    future = executor.submit(
        copy_context().run,
        _tracked_build_bundle,
        market,
        ticker,
        analysis_date,
        scope,
        build_origin,
        maintenance_token,
    )
    try:
        bundle = future.result(timeout=max(0.001, timeout_seconds))
    except FutureTimeoutError as exc:
        future.cancel()
        executor.shutdown(wait=False, cancel_futures=True)
        raise BundleBuildDeadlineExceeded(
            f"fresh bundle build exceeded {max(0.001, timeout_seconds):.3f}s remaining deadline"
        ) from exc
    except Exception:
        executor.shutdown(wait=True)
        raise
    executor.shutdown(wait=True)
    return bundle

PANEL_SCOPE_TO_PANEL_KEY: dict[str, str] = {
    "headlines": "headlines",
    "community": "community",
    "financials": "financials",
    "reports": "broker_reports",
    "official": "official_filings",
    "company_overview": "company_overview",
}
PANEL_KEY_TO_SCOPE: dict[str, str] = {
    value: key
    for key, value in PANEL_SCOPE_TO_PANEL_KEY.items()
}
PANEL_SCOPE_TO_STATUS_KEY: dict[str, str] = {
    "company_overview": "overview",
    "financials": "financials",
    "reports": "reports",
    "official": "official",
    "headlines": "news",
    "community": "community",
}
LEGACY_SOURCE_LABEL_ALIASES: dict[str, str] = {
    "OpenDART company overview": "OpenDART 회사개요",
    "KRX listing info": "KRX 상장정보",
    "OpenDART financial statements": "OpenDART 재무제표",
    "ThinkPool structured signal": "ThinkPool 구조화 시그널",
    "Naver broker reports": "Naver 증권사 리포트",
    "OpenDART management commentary": "OpenDART 경영진 코멘터리 대체",
    "OpenDART disclosures": "OpenDART 공시",
    "OpenDART report body": "OpenDART 본문",
    "OpenDART note sections": "OpenDART 주석",
    "Naver finance news": "Naver 금융 뉴스",
    "Korean policy feeds": "정책 피드",
    "OpenDART insider activity": "OpenDART 내부자/공시 보강",
    "Toss community": "Toss 커뮤니티",
}

_KR_KIS_PREFIXED_CODE_RE = re.compile(r"^A(\d{6})$")
_KR_NUMERIC_CODE_RE = re.compile(r"^\d{6}$")
_KR_SUFFIXED_CODE_RE = re.compile(r"^(\d{6})\.(KS|KQ)$")
TYPED_PANEL_META_KEYS = (
    "company_profile",
    "statement_format",
    "statement_groups",
    "statement_history_groups",
    "report_entries",
    "filing_entries",
    "headline_entries",
    "community_entries",
)
DEFAULT_PREFETCH_SCOPES = ("financials", "reports", "official")


class PrefetchRequest(BaseModel):
    scopes: list[str] = Field(default_factory=list)
    force_refresh: bool = False


class SourceMaintenanceStartRequest(BaseModel):
    source: str
    origin: str = "operator"
    drain_timeout_seconds: float = Field(default=30.0, ge=0.0, le=300.0)


class SourceMaintenanceEndRequest(BaseModel):
    # Legacy clients may still send this field.  The authenticated control plane
    # deliberately ignores it because an internal build lease is never exposed.
    lease_token: str | None = None


class SECRecoveryProbeRequest(BaseModel):
    ticker: str = "MSFT"
    scope: str = "financials"
    force_refresh: bool = True
    confirm_external_contact: bool = False
    nonce: str = Field(min_length=16, max_length=128)
    expected_last_sent_at_utc: str
    diagnostic_only: bool = False
    confirm_exact_url_browser_success: bool = False
    confirm_http2_transport_change: bool = False
    confirm_edgar_client_request_shape: bool = False
    confirm_browser_tls_declared_identity: bool = False


class CFTCRefreshRequest(BaseModel):
    product_code: str
    origin: str
    confirm_external_contact: bool = False
    reset_source_gate: bool = False


def _sec_ops_token() -> str:
    secret_file = Path(
        os.getenv("SEC_OPS_TOKEN_FILE", "/run/secrets/sec_ops_token")
    )
    try:
        value = secret_file.read_text(encoding="utf-8").strip()
    except OSError:
        # Test/development override only.  Production Compose sets the secret
        # file and SEC_OPS_AUTH_REQUIRED=true.
        value = os.getenv("SEC_OPS_TOKEN", "").strip()
    return value


def _require_sec_ops(provided: str | None) -> None:
    required = os.getenv("SEC_OPS_AUTH_REQUIRED", "true").strip().lower()
    if required in {"0", "false", "no", "off"}:
        return
    expected = _sec_ops_token()
    if not expected or not secrets.compare_digest(expected, provided or ""):
        raise HTTPException(status_code=403, detail="invalid SEC ops credential")


def _consume_sec_recovery_nonce(nonce: str) -> None:
    if re.fullmatch(r"[A-Za-z0-9._:-]{16,128}", nonce) is None:
        raise HTTPException(status_code=400, detail="invalid SEC recovery nonce")
    root = Path(get_settings().data_root) / "diagnostics" / "sec-recovery-nonces"
    root.mkdir(parents=True, exist_ok=True)
    key = __import__("hashlib").sha256(nonce.encode()).hexdigest()
    target = root / key
    try:
        descriptor = os.open(target, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o640)
    except FileExistsError as exc:
        raise HTTPException(status_code=409, detail="SEC recovery nonce already consumed") from exc
    try:
        os.write(descriptor, datetime.now(timezone.utc).isoformat().encode())
        os.fsync(descriptor)
    finally:
        os.close(descriptor)
    directory = os.open(root, os.O_RDONLY)
    try:
        os.fsync(directory)
    finally:
        os.close(directory)


def _sec_diagnostic_override_matches(expected_last_sent_at_utc: str) -> bool:
    configured = os.getenv("SEC_RECOVERY_DIAGNOSTIC_ANCHOR", "").strip()
    if not configured:
        return False
    try:
        configured_at = datetime.fromisoformat(configured.replace("Z", "+00:00")).astimezone(timezone.utc)
        expected_at = datetime.fromisoformat(
            expected_last_sent_at_utc.replace("Z", "+00:00")
        ).astimezone(timezone.utc)
    except ValueError:
        return False
    return configured_at == expected_at


class InstrumentProfileRequest(BaseModel):
    market: str
    symbol: str
    name: str | None = None
    exchange: str | None = None
    sector: str | None = None
    industry: str | None = None
    source: str = "context-service"
    as_of_date: str | None = None
    metadata: dict[str, Any] = Field(default_factory=dict)


class PositionBreakEvenRequest(BaseModel):
    market: str
    symbol: str
    account_scope: str = "default"
    quantity: float | None = None
    average_price: float | None = None
    break_even_price: float | None = None
    fees: float | None = None
    taxes: float | None = None
    currency: str | None = None
    source: str = "context-service"
    as_of: str | None = None
    metadata: dict[str, Any] = Field(default_factory=dict)


@dataclass
class PrefetchResult:
    scope: str
    status: str
    error: str | None = None


def now_iso() -> str:
    return datetime.now(timezone.utc).isoformat().replace("+00:00", "Z")


def _source_entry(
    source_id: str,
    *,
    name: str,
    reliability_tier: str,
    noise_level: str,
    market_relevance: str,
    cache_ttl_seconds: int,
) -> dict[str, Any]:
    return {
        "id": source_id,
        "source": name,
        "reliability_tier": reliability_tier,
        "noise_level": noise_level,
        "market_relevance": market_relevance,
        "cache_ttl_seconds": cache_ttl_seconds,
    }


def _build_source_catalog(cache_ttl_seconds: int) -> dict[str, dict[str, list[dict[str, Any]]]]:
    return {
        "kr": {
            "community": [
                _source_entry("naver_discussion", name="Naver 종토방", reliability_tier="Medium", noise_level="High", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("thinkpool_discussion", name="ThinkPool 토론", reliability_tier="Medium", noise_level="Medium", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("toss_community", name="Toss 커뮤니티", reliability_tier="Low", noise_level="High", market_relevance="Medium", cache_ttl_seconds=cache_ttl_seconds),
            ],
            "headlines": [
                _source_entry("naver_finance_company_news", name="Naver 금융 뉴스", reliability_tier="High", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("global_wire_news", name="해외 와이어 (Yahoo Finance)", reliability_tier="High", noise_level="Medium", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("policy_feed", name="정책 피드", reliability_tier="High", noise_level="Low", market_relevance="Medium", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("insider_activity", name="OpenDART 내부자/공시 보강", reliability_tier="High", noise_level="Low", market_relevance="Medium", cache_ttl_seconds=cache_ttl_seconds),
            ],
            "reports": [
                _source_entry("thinkpool_issue_news_report_snapshot", name="ThinkPool 구조화 시그널", reliability_tier="Medium", noise_level="Medium", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("broker_reports", name="Naver 증권사 리포트", reliability_tier="Medium", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("earnings_call_transcript", name="OpenDART 경영진 코멘터리 대체", reliability_tier="High", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
            ],
            "official": [
                _source_entry("opendart_disclosures", name="OpenDART 공시", reliability_tier="High", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("opendart_report_body", name="OpenDART 본문", reliability_tier="High", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("opendart_note_sections", name="OpenDART 주석", reliability_tier="High", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
            ],
            "financials": [
                _source_entry("opendart_financial_statements", name="OpenDART 재무제표", reliability_tier="High", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
            ],
            "market": [
                _source_entry("ls_price_snapshot", name="LS 현재가 스냅샷", reliability_tier="High", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("ls_orderbook_store", name="LS 실시간 10레벨 호가 store", reliability_tier="High", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("ls_selected_stock_short_loan", name="LS 선택종목 공매도·대차 추이", reliability_tier="High", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("ls_domestic_future_summary", name="LS 국내선물 현재가·호가·미결제", reliability_tier="High", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("krx_derivatives_daily_trading", name="KRX 파생 일별매매정보", reliability_tier="High", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("krx_index_context", name="KRX 지수 컨텍스트 (벤치마크/업종/SOX)", reliability_tier="High", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("fred_us_kr_macro_linkage", name="FRED 미국→한국 매크로 링키지", reliability_tier="High", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("kalshi_prediction_markets", name="Kalshi 연준 예측시장", reliability_tier="High", noise_level="Medium", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("polymarket_prediction_markets", name="Polymarket 연준 예측시장", reliability_tier="Medium", noise_level="Medium", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("cme_zq_rate_expectations", name="CME Fed Funds 선물(ZQ) 기간구조", reliability_tier="High", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
            ],
            "company_overview": [
                _source_entry("opendart_company_overview", name="OpenDART 회사개요", reliability_tier="High", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("krx_listing_info", name="KRX 상장정보", reliability_tier="High", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
            ],
        },
        "us": {
            "community": [
                _source_entry("stocktwits", name="StockTwits", reliability_tier="Medium", noise_level="High", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("reddit", name="Reddit", reliability_tier="Low", noise_level="High", market_relevance="Medium", cache_ttl_seconds=cache_ttl_seconds),
            ],
            "headlines": [
                _source_entry("finnhub_company_news", name="Finnhub 종목 뉴스", reliability_tier="High", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("finnhub_global_news", name="Finnhub 글로벌 뉴스", reliability_tier="Medium", noise_level="Medium", market_relevance="Medium", cache_ttl_seconds=cache_ttl_seconds),
            ],
            "reports": [
                _source_entry("broker_reports", name="브로커 코멘터리 다이제스트", reliability_tier="Medium", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("earnings_call_transcript", name="실적발표/공시 내러티브", reliability_tier="High", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
            ],
            "official": [
                _source_entry("sec_filing_body", name="SEC 공시 본문", reliability_tier="High", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("sec_note_sections", name="SEC 주석", reliability_tier="High", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
            ],
            "financials": [
                _source_entry("sec_companyfacts_xbrl", name="SEC XBRL / fallback", reliability_tier="High", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
            ],
            "market": [
                _source_entry("us_market_microstructure", name="US market microstructure", reliability_tier="Medium", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("options_chain_analysis", name="Options chain analysis", reliability_tier="Medium", noise_level="Medium", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("short_interest", name="Short-interest context", reliability_tier="Medium", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("ls_cftc_overseas_future_proxy", name="LS NQ/ES 시세 + CFTC 주간 포지션", reliability_tier="High", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("fred_macro_regime", name="FRED 미국 매크로 국면", reliability_tier="High", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("kalshi_prediction_markets", name="Kalshi 연준 예측시장", reliability_tier="High", noise_level="Medium", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("polymarket_prediction_markets", name="Polymarket 연준 예측시장", reliability_tier="Medium", noise_level="Medium", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("cme_zq_rate_expectations", name="CME Fed Funds 선물(ZQ) 기간구조", reliability_tier="High", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
            ],
            "company_overview": [
                _source_entry("finnhub_company_overview", name="Finnhub company profile2 + metric", reliability_tier="Medium", noise_level="Low", market_relevance="High", cache_ttl_seconds=cache_ttl_seconds),
                _source_entry("market_snapshot", name="US market snapshot", reliability_tier="Medium", noise_level="Low", market_relevance="Medium", cache_ttl_seconds=cache_ttl_seconds),
            ],
        },
    }


def _build_health_profiles_payload() -> dict[str, Any]:
    return {
        "kr": {
            "bundle": dict(get_kr_context_scope_profile("bundle").__dict__),
            "panel": dict(get_kr_context_scope_profile("reports").__dict__),
        },
        "us": {
            "bundle": dict(get_us_context_scope_profile("bundle").__dict__),
            "panel": dict(get_us_context_scope_profile("reports").__dict__),
        },
    }


def _build_health_board_payload(settings: Any) -> dict[str, Any]:
    return {
        "status": "ok",
        "service": "context-service",
        "data_root": str(settings.data_root),
        "bundle_ttl_seconds": settings.bundle_ttl_seconds,
        "cache_ttl_seconds": settings.bundle_ttl_seconds,
        "bundle_scopes": sorted(
            set(PANEL_SCOPE_TO_PANEL_KEY)
            | {"bundle", "info", "market", "news", "sentiment", "fundamentals"}
        ),
        "markets": _build_source_catalog(settings.bundle_ttl_seconds),
        "profiles": _build_health_profiles_payload(),
        "recent_builds": load_recent_bundle_build_history(limit=12),
    }


def _normalize_market(market: str) -> str:
    normalized = (market or "").strip().lower()
    if normalized not in {"kr", "us"}:
        raise HTTPException(status_code=400, detail="market must be 'kr' or 'us'")
    return normalized


def _normalize_source_labels(sources: list[dict[str, Any]]) -> list[dict[str, Any]]:
    normalized_sources: list[dict[str, Any]] = []
    for source in sources:
        item = dict(source)
        source_name = str(item.get("source") or "").strip()
        if source_name in LEGACY_SOURCE_LABEL_ALIASES:
            item["source"] = LEGACY_SOURCE_LABEL_ALIASES[source_name]
        normalized_sources.append(item)
    return normalized_sources


def _normalize_ticker(ticker: str) -> str:
    normalized = (ticker or "").strip().upper()
    if not normalized:
        raise HTTPException(status_code=400, detail="ticker is required")
    return normalized


def _canonical_cache_ticker(market: str, ticker: str) -> str:
    normalized = _normalize_ticker(ticker)
    if market != "kr":
        return normalized
    if match := _KR_KIS_PREFIXED_CODE_RE.fullmatch(normalized):
        return match.group(1)
    if match := _KR_SUFFIXED_CODE_RE.fullmatch(normalized):
        return match.group(1)
    if _KR_NUMERIC_CODE_RE.fullmatch(normalized):
        return normalized
    return normalized


def _apply_requested_ticker_alias(bundle: dict[str, Any], requested_ticker: str) -> dict[str, Any]:
    aliased = deepcopy(bundle)
    aliased["ticker"] = requested_ticker
    if "requested_ticker" in aliased:
        aliased["requested_ticker"] = requested_ticker
    overview = aliased.get("overview")
    if isinstance(overview, dict):
        overview["requested_ticker"] = requested_ticker
    if str(aliased.get("market") or "").lower() == "us":
        anchor = sec_cooldown_anchor()
        recovery_required = bool(anchor.get("recovery_probe_required"))
        aliased["source_recovery"] = {
            **dict(aliased.get("source_recovery") or {}),
            "sec": {
                "status": "unavailable" if recovery_required else "available",
                "recovery_required": recovery_required,
                "ready_for_controlled_probe": bool(anchor.get("ready")),
                "last_sent_at": anchor.get("last_sent_at_utc"),
                "next_eligible_at": anchor.get("next_eligible_at_utc"),
                "last_result": anchor.get("last_result"),
                "last_status_code": anchor.get("last_status_code"),
                "stale": recovery_required,
            },
        }
    return aliased


def _normalize_scope(scope: str | None) -> str:
    normalized = (scope or "bundle").strip().lower().replace("-", "_")
    aliases = {
        "": "bundle",
        "all": "bundle",
        "bundle": "bundle",
        "overview": "company_overview",
        "company_overview": "company_overview",
        "info": "info",
        "headlines": "headlines",
        "news": "news",
        "community": "community",
        "official": "official",
        "reports": "reports",
        "financials": "financials",
        "market": "market",
        "sentiment": "sentiment",
        "fundamentals": "fundamentals",
    }
    if normalized not in aliases:
        raise HTTPException(status_code=400, detail="unsupported context scope")
    return aliases[normalized]


def _is_tradingagents_consumer(consumer: str | None) -> bool:
    normalized = (consumer or "").strip().lower().replace("-", "_")
    return normalized in {"tradingagents", "trading_agents", "agent", "agents"}


def _build_bundle(market: str, ticker: str, analysis_date: str, scope: str) -> dict[str, Any]:
    if market == "kr":
        from .providers.kr import build_kr_bundle

        return build_kr_bundle(ticker, analysis_date, scope=scope)
    from .providers.us import build_us_bundle

    return build_us_bundle(ticker, analysis_date, scope=scope)


def _tracked_build_bundle(
    market: str,
    ticker: str,
    analysis_date: str,
    scope: str,
    build_origin: str,
    maintenance_token: str | None,
) -> dict[str, Any]:
    with source_maintenance.build(build_origin, maintenance_token):
        return _build_bundle(market, ticker, analysis_date, scope)


def _with_bundle_defaults(bundle: dict[str, Any], *, cache_ttl_seconds: int, scope: str) -> dict[str, Any]:
    normalized_bundle = normalize_bundle_contract(bundle)
    normalized_bundle.setdefault("cache_ttl_seconds", cache_ttl_seconds)
    normalized_bundle.setdefault("scope", scope)
    return normalized_bundle


def _build_slowest_sources(source_timings_ms: Any, *, limit: int = 3) -> list[dict[str, Any]]:
    if not isinstance(source_timings_ms, dict):
        return []
    ranked = []
    for source, raw_elapsed_ms in source_timings_ms.items():
        if not isinstance(source, str):
            continue
        try:
            elapsed_ms = int(raw_elapsed_ms)
        except Exception:
            continue
        if elapsed_ms <= 0:
            continue
        ranked.append({"source": source, "elapsed_ms": elapsed_ms})
    ranked.sort(key=lambda item: item["elapsed_ms"], reverse=True)
    return ranked[:limit]


def _record_bundle_build_history(
    *,
    market: str,
    ticker: str,
    analysis_date: str,
    scope: str,
    force_refresh: bool,
    build_kind: str,
    build_elapsed_ms: int,
    bundle: dict[str, Any],
    build_error: str | None = None,
) -> None:
    append_bundle_build_history(
        {
            "recorded_at": now_iso(),
            "bundle_generated_at": bundle.get("generated_at"),
            "market": market,
            "ticker": ticker,
            "analysis_date": analysis_date,
            "scope": scope,
            "status": bundle.get("status", "unknown"),
            "force_refresh": force_refresh,
            "build_kind": build_kind,
            "build_elapsed_ms": build_elapsed_ms,
            "warning_count": len(bundle.get("warnings", []) or []),
            "source_count": len(bundle.get("source_timings_ms", {}) or {}),
            "slow_sources": _build_slowest_sources(bundle.get("source_timings_ms", {})),
            "stale_reason": bundle.get("stale_reason"),
            "build_error": build_error,
        }
    )


def _load_or_build_bundle(
    market: str,
    ticker: str,
    analysis_date: str,
    force_refresh: bool = False,
    scope: str = "bundle",
    max_staleness_seconds: int | None = None,
    register: bool = True,
    consumer: str | None = None,
    build_origin: str = "internal:unspecified",
    maintenance_token: str | None = None,
) -> dict[str, Any]:
    settings = get_settings()
    requested_ticker = ticker
    cache_ticker = _canonical_cache_ticker(market, ticker)
    cache_key = f"{market}:{cache_ticker}:{analysis_date}:{scope}"
    # Callers that need the freshest data (e.g. TradingAgents) pass a small
    # max_staleness_seconds; the background refresher passes its interval. None = the
    # normal bundle TTL; 0 forces a rebuild.
    effective_ttl = (
        settings.bundle_ttl_seconds
        if max_staleness_seconds is None
        else max(0, int(max_staleness_seconds))
    )
    maintenance_cache_only = source_maintenance.cache_only_required(maintenance_token)
    if register and source_maintenance.registration_allowed():
        refresher = get_refresher()
        if refresher is not None:
            refresher.register(market, cache_ticker, analysis_date, scope)
    if not force_refresh and effective_ttl > 0:
        cached = bundle_cache.get(cache_key, effective_ttl)
        if cached is not None:
            normalized_cached = _with_bundle_defaults(
                cached,
                cache_ttl_seconds=settings.bundle_ttl_seconds,
                scope=scope,
            )
            return _apply_requested_ticker_alias(normalized_cached, requested_ticker)
        stored = load_cached_bundle(
            market,
            cache_ticker,
            effective_ttl,
            analysis_date,
            scope=scope,
        )
        if stored is not None:
            normalized_stored = _with_bundle_defaults(
                stored,
                cache_ttl_seconds=settings.bundle_ttl_seconds,
                scope=scope,
            )
            bundle_cache.set(cache_key, normalized_stored)
            return _apply_requested_ticker_alias(normalized_stored, requested_ticker)

    if maintenance_cache_only:
        stale = load_cached_bundle(
            market,
            cache_ticker,
            ttl_seconds=365 * 24 * 60 * 60,
            analysis_date=analysis_date,
            scope=scope,
        ) or load_latest_bundle(
            market,
            cache_ticker,
            ttl_seconds=365 * 24 * 60 * 60,
            scope=scope,
        )
        if stale is None:
            raise SourceMaintenanceBlocked(
                "context source maintenance is active; no cache is available for this request"
            )
        normalized_stale = _with_bundle_defaults(
            deepcopy(stale),
            cache_ttl_seconds=settings.bundle_ttl_seconds,
            scope=scope,
        )
        normalized_stale["status"] = "stale"
        normalized_stale["stale_reason"] = "source maintenance cache-only lease"
        return _apply_requested_ticker_alias(normalized_stale, requested_ticker)

    build_started_at = time()
    # 항상 fresh를 우선한다. 소스 문제로 build가 실패하면 즉시 캐시로 폴백하지 않고
    # bundle_build_max_attempts 만큼 재시도한 뒤, 그래도 못 얻을 때만 캐시(stale)를 준다.
    max_attempts = settings.bundle_build_max_attempts
    backoff = settings.bundle_build_retry_backoff_seconds
    deadline_at = monotonic() + settings.bundle_build_deadline_seconds
    bundle = None
    exc: Exception | None = None
    for _attempt in range(max_attempts):
        remaining = deadline_at - monotonic()
        if remaining <= 0:
            exc = BundleBuildDeadlineExceeded(
                f"fresh bundle build exceeded {settings.bundle_build_deadline_seconds:.3f}s deadline"
            )
            break
        try:
            bundle = _build_bundle_before_deadline(
                market,
                ticker,
                analysis_date,
                scope,
                timeout_seconds=remaining,
                build_origin=build_origin,
                maintenance_token=maintenance_token,
            )
            exc = None
            break
        except BundleBuildDeadlineExceeded as build_error:
            exc = build_error
            break
        except Exception as build_error:
            exc = build_error
            if _attempt + 1 < max_attempts and backoff > 0:
                retry_delay = backoff * (_attempt + 1)
                remaining = deadline_at - monotonic()
                if remaining <= retry_delay:
                    if remaining > 0:
                        sleep(remaining)
                    exc = BundleBuildDeadlineExceeded(
                        f"fresh bundle build exceeded {settings.bundle_build_deadline_seconds:.3f}s deadline during retry backoff"
                    )
                    break
                sleep(retry_delay)
    if exc is not None:
        stale = load_cached_bundle(
            market,
            cache_ticker,
            ttl_seconds=365 * 24 * 60 * 60,
            analysis_date=analysis_date,
            scope=scope,
        )
        if stale is None:
            stale = load_latest_bundle(
                market,
                cache_ticker,
                ttl_seconds=365 * 24 * 60 * 60,
                scope=scope,
            )
        if stale is None and scope != "bundle":
            stale = load_cached_bundle(
                market,
                cache_ticker,
                ttl_seconds=365 * 24 * 60 * 60,
                analysis_date=analysis_date,
                scope="bundle",
            )
        if stale is None and scope != "bundle":
            stale = load_latest_bundle(
                market,
                cache_ticker,
                ttl_seconds=365 * 24 * 60 * 60,
                scope="bundle",
            )
        if stale is not None:
            stale.setdefault("warnings", []).append(
                f"fresh bundle build failed, serving cached copy: {exc}"
            )
            stale["status"] = "stale"
            stale["stale_reason"] = str(exc)
            stale["scope"] = scope
            normalized_stale = _with_bundle_defaults(
                stale,
                cache_ttl_seconds=settings.bundle_ttl_seconds,
                scope=scope,
            )
            normalized_stale["stale_reason"] = str(exc)
            bundle_cache.set(cache_key, normalized_stale)
            _record_bundle_build_history(
                market=market,
                ticker=requested_ticker,
                analysis_date=analysis_date,
                scope=scope,
                force_refresh=force_refresh,
                build_kind="stale_fallback",
                build_elapsed_ms=int((time() - build_started_at) * 1000),
                bundle=normalized_stale,
                build_error=str(exc),
            )
            return _apply_requested_ticker_alias(normalized_stale, requested_ticker)
        raise exc

    normalized_bundle = _with_bundle_defaults(
        bundle,
        cache_ttl_seconds=settings.bundle_ttl_seconds,
        scope=scope,
    )
    stored_bundle = deepcopy(normalized_bundle)
    stored_bundle["ticker"] = cache_ticker
    stored_bundle["requested_ticker"] = cache_ticker
    if isinstance(stored_bundle.get("overview"), dict):
        stored_bundle["overview"]["requested_ticker"] = cache_ticker
    store_result = store_bundle(stored_bundle)
    tradingagents_consumer = _is_tradingagents_consumer(consumer)
    if store_result is False and not tradingagents_consumer:
        existing = load_cached_bundle(
            market,
            cache_ticker,
            ttl_seconds=365 * 24 * 60 * 60,
            analysis_date=analysis_date,
            scope=scope,
        )
        if existing is None:
            existing = load_latest_bundle(
                market,
                cache_ticker,
                ttl_seconds=365 * 24 * 60 * 60,
                scope=scope,
            )
        if existing is not None:
            normalized_existing = _with_bundle_defaults(
                existing,
                cache_ttl_seconds=settings.bundle_ttl_seconds,
                scope=scope,
            )
            bundle_cache.set(cache_key, normalized_existing)
            _record_bundle_build_history(
                market=market,
                ticker=requested_ticker,
                analysis_date=analysis_date,
                scope=scope,
                force_refresh=force_refresh,
                build_kind="unchanged_refresh",
                build_elapsed_ms=int((time() - build_started_at) * 1000),
                bundle=normalized_existing,
            )
            return _apply_requested_ticker_alias(normalized_existing, requested_ticker)
    if not tradingagents_consumer:
        bundle_cache.set(cache_key, stored_bundle)
    _record_bundle_build_history(
        market=market,
        ticker=requested_ticker,
        analysis_date=analysis_date,
        scope=scope,
        force_refresh=force_refresh,
        build_kind="force_refresh" if force_refresh else "fresh_build",
        build_elapsed_ms=int((time() - build_started_at) * 1000),
        bundle=normalized_bundle,
    )
    return _apply_requested_ticker_alias(normalized_bundle, requested_ticker)


def _build_panel_response(bundle: dict[str, Any], panel_key: str) -> dict[str, Any]:
    settings = get_settings()
    panel = normalize_panel_contract(dict((bundle.get("panels") or {}).get(panel_key) or {}))
    if panel_key == "financials":
        panel_meta = panel.get("meta")
        if isinstance(panel_meta, dict) and not panel_meta.get("statement_history_groups"):
            market = str(bundle.get("market") or "").strip().lower()
            ticker = str(bundle.get("ticker") or "").strip()
            analysis_date = str(bundle.get("analysis_date") or "").strip() or None
            if market in {"kr", "us"} and ticker:
                panel_meta["statement_history_groups"] = build_statement_history_groups(
                    ticker,
                    curr_date=analysis_date,
                    market=market,
                )
                panel["meta"] = panel_meta
    if not panel.get("sources"):
        panel_scope = PANEL_KEY_TO_SCOPE.get(panel_key)
        source_catalog = _build_source_catalog(settings.bundle_ttl_seconds)
        if panel_scope and panel_scope in source_catalog.get(bundle.get("market", ""), {}):
            group_status_key = PANEL_SCOPE_TO_STATUS_KEY.get(panel_scope, panel_scope)
            inherited_status = bundle.get("source_status", {}).get(
                group_status_key,
                bundle.get("status", panel.get("status", "empty")),
            )
            panel["sources"] = [
                {
                    **entry,
                    "status": inherited_status,
                    "last_refresh_at": bundle.get("generated_at"),
                    "cache_ttl_seconds": bundle.get("cache_ttl_seconds") or settings.bundle_ttl_seconds,
                    "preview": "",
                }
                for entry in source_catalog.get(bundle.get("market", ""), {}).get(panel_scope, [])
            ]
    if panel.get("sources"):
        panel["sources"] = _normalize_source_labels(list(panel.get("sources") or []))
    panel["warnings"] = bundle.get("warnings", [])
    panel["source_timings_ms"] = bundle.get("source_timings_ms", {})
    panel["bundle_status"] = bundle.get("status", panel.get("status", "empty"))
    panel["scope"] = bundle.get("scope", "bundle")
    panel["source_status"] = bundle.get("source_status", {})
    panel["stale_reason"] = bundle.get("stale_reason")
    panel["last_refresh_at"] = bundle.get("generated_at")
    panel["cache_ttl_seconds"] = bundle.get("cache_ttl_seconds") or settings.bundle_ttl_seconds
    panel_meta = panel.get("meta", {})
    if isinstance(panel_meta, dict):
        for key in TYPED_PANEL_META_KEYS:
            value = panel_meta.get(key)
            if isinstance(value, list):
                panel[key] = list(value)
            elif isinstance(value, dict):
                panel[key] = dict(value)
    return panel


def _panel_response_for_scope(
    market: str,
    ticker: str,
    analysis_date: str,
    *,
    force_refresh: bool,
    scope: str,
    maintenance_token: str | None = None,
) -> dict[str, Any]:
    normalized_market = _normalize_market(market)
    normalized_ticker = _normalize_ticker(ticker)
    load_kwargs: dict[str, Any] = {
        "force_refresh": force_refresh,
        "scope": scope,
        "build_origin": f"route:panel:{scope}",
    }
    if maintenance_token is not None:
        load_kwargs["maintenance_token"] = maintenance_token
    bundle = _load_or_build_bundle(
        normalized_market,
        normalized_ticker,
        analysis_date,
        **load_kwargs,
    )
    return _build_panel_response(bundle, PANEL_SCOPE_TO_PANEL_KEY[scope])


def _normalize_prefetch_scopes(scopes: list[str] | None) -> list[str]:
    requested_scopes = scopes or list(DEFAULT_PREFETCH_SCOPES)
    normalized_scopes: list[str] = []
    seen: set[str] = set()
    for raw_scope in requested_scopes:
        normalized = _normalize_scope(raw_scope)
        if normalized == "bundle" or normalized in PANEL_SCOPE_TO_PANEL_KEY:
            if normalized not in seen:
                normalized_scopes.append(normalized)
                seen.add(normalized)
            continue
        raise HTTPException(status_code=400, detail="unsupported prefetch scope")
    return normalized_scopes


def _prefetch_scopes(
    market: str,
    ticker: str,
    analysis_date: str,
    *,
    scopes: list[str] | None,
    force_refresh: bool,
) -> dict[str, Any]:
    normalized_market = _normalize_market(market)
    normalized_ticker = _normalize_ticker(ticker)
    normalized_scopes = _normalize_prefetch_scopes(scopes)
    started_at = perf_counter()
    results: list[PrefetchResult] = []

    for scope in normalized_scopes:
        try:
            bundle = _load_or_build_bundle(
                normalized_market,
                normalized_ticker,
                analysis_date,
                force_refresh=force_refresh,
                scope=scope,
                build_origin=f"worker:prefetch:{scope}",
            )
            results.append(PrefetchResult(scope=scope, status=str(bundle.get("status") or "ok")))
        except HTTPException:
            raise
        except Exception as exc:
            results.append(PrefetchResult(scope=scope, status="error", error=str(exc)))

    failed_scopes = [
        {"scope": result.scope, "error": result.error or "prefetch failed"}
        for result in results
        if result.error
    ]
    warmed_scopes = [result.scope for result in results if not result.error]
    scope_status = {result.scope: result.status for result in results}
    status = "ok"
    if failed_scopes and warmed_scopes:
        status = "partial"
    elif failed_scopes:
        status = "error"

    return {
        "status": status,
        "market": normalized_market,
        "ticker": normalized_ticker,
        "analysis_date": analysis_date,
        "requested_scopes": normalized_scopes,
        "warmed_scopes": warmed_scopes,
        "failed_scopes": failed_scopes,
        "scope_status": scope_status,
        "cache_ttl_seconds": get_settings().bundle_ttl_seconds,
        "elapsed_ms": round((perf_counter() - started_at) * 1000, 2),
    }


def create_app() -> FastAPI:
    settings = get_settings()
    harden_sec_recovery_file_permissions(settings.data_root)
    app = FastAPI(title="MyTradingDesk Context Service", version="0.1.0")
    install_error_handlers(app)

    @app.exception_handler(SourceMaintenanceBlocked)
    async def source_maintenance_blocked(
        _request: Request,
        exc: SourceMaintenanceBlocked,
    ) -> JSONResponse:
        # Maintenance is an expected availability state, not an internal
        # server error.  Keep a machine-readable status for panel clients.
        details = {
            "status": "unavailable",
            "reason": "source_maintenance",
            "detail": str(exc),
        }
        return error_response(
            409,
            details,
            message=str(exc),
        )

    @app.post("/api/ops/source-maintenance/start")
    def start_source_maintenance(
        payload: SourceMaintenanceStartRequest,
        sec_ops_token: str | None = Header(None, alias="X-SEC-Ops-Token"),
    ) -> dict[str, object]:
        _require_sec_ops(sec_ops_token)
        try:
            result = source_maintenance.begin(
                payload.source,
                payload.origin,
                payload.drain_timeout_seconds,
            )
            result.pop("lease_token", None)
            return result
        except ValueError as exc:
            raise HTTPException(status_code=400, detail=str(exc)) from exc
        except SourceMaintenanceBlocked as exc:
            raise HTTPException(status_code=409, detail=str(exc)) from exc

    @app.get("/api/ops/source-maintenance/status")
    def source_maintenance_status() -> dict[str, object]:
        status = source_maintenance.status()
        status["sec_cooldown"] = sec_cooldown_anchor()
        status["sec_rate_gate"] = sec_rate_gate_status()
        return status

    @app.post("/api/ops/source-maintenance/end")
    def end_source_maintenance(
        _payload: SourceMaintenanceEndRequest,
        sec_ops_token: str | None = Header(None, alias="X-SEC-Ops-Token"),
    ) -> dict[str, object]:
        _require_sec_ops(sec_ops_token)
        try:
            return source_maintenance.end_by_operator()
        except SourceMaintenanceBlocked as exc:
            raise HTTPException(status_code=409, detail=str(exc)) from exc

    @app.post("/api/ops/sec/recovery-probe")
    def sec_recovery_probe(
        payload: SECRecoveryProbeRequest,
        sec_ops_token: str | None = Header(None, alias="X-SEC-Ops-Token"),
    ) -> dict[str, object]:
        _require_sec_ops(sec_ops_token)
        configured_ticker = os.getenv("SEC_RECOVERY_PROBE_TICKER", "MSFT").strip().upper()
        if configured_ticker == "AAPL" or not configured_ticker:
            raise HTTPException(status_code=503, detail="SEC recovery target must be non-AAPL")
        if payload.ticker.strip().upper() != configured_ticker:
            raise HTTPException(status_code=403, detail="SEC recovery ticker is server-fixed")
        if payload.scope != "financials" or not payload.force_refresh:
            raise HTTPException(status_code=403, detail="SEC recovery shape is fixed to forced financials")
        if not payload.confirm_external_contact:
            raise HTTPException(status_code=403, detail="explicit SEC external-contact confirmation required")
        if payload.diagnostic_only and not payload.confirm_exact_url_browser_success:
            raise HTTPException(
                status_code=403,
                detail="diagnostic override requires exact ticker-map browser-success confirmation",
            )
        if payload.confirm_http2_transport_change or payload.confirm_browser_tls_declared_identity:
            raise HTTPException(
                status_code=409,
                detail=(
                    "legacy SEC transport override is retired; "
                    "use confirm_edgar_client_request_shape"
                ),
            )
        if payload.confirm_edgar_client_request_shape and payload.diagnostic_only:
            raise HTTPException(
                status_code=403,
                detail="EDGAR client-shape recovery override requires a full probe",
            )
        if source_maintenance.status().get("active_build_count") != 0:
            raise HTTPException(status_code=409, detail="active context build must be zero")
        preflight = sec_recovery_preflight(payload.expected_last_sent_at_utc)
        if not preflight.get("ok"):
            raise HTTPException(status_code=409, detail={"stage": "anchor_preflight", **preflight})
        diagnostic_override = payload.diagnostic_only and _sec_diagnostic_override_matches(
            payload.expected_last_sent_at_utc
        )
        transport_override_kind = None
        if payload.confirm_edgar_client_request_shape:
            transport_override_kind = "edgar_client_request_shape"
        transport_override = bool(transport_override_kind) and _sec_diagnostic_override_matches(
            payload.expected_last_sent_at_utc
        )
        if not preflight.get("ready") and not diagnostic_override and not transport_override:
            raise HTTPException(status_code=409, detail={"stage": "time_gate", **preflight})
        artifacts_before = sec_recovery_artifact_status(configured_ticker)
        if artifacts_before.get("ticker_map_valid"):
            raise HTTPException(status_code=409, detail="ticker map already exists; recovery probe not admissible")
        _consume_sec_recovery_nonce(payload.nonce)

        lease_token = ""
        panel: dict[str, Any] = {}
        verdict: dict[str, object] = {
            "recovery_required": True,
            "target": configured_ticker,
            "scope": "financials",
            "diagnostic_only": payload.diagnostic_only,
            "diagnostic_override": diagnostic_override,
            "transport_override": transport_override,
            "transport_override_kind": transport_override_kind,
            "preflight": preflight,
            "evidence_before": {
                key: preflight.get(key)
                for key in (
                    "state_sha256",
                    "audit_sha256",
                    "audit_chain_sha256",
                    "audit_chain_members",
                    "state_mode",
                    "audit_mode",
                )
            },
            "artifacts_before": artifacts_before,
            "stages": {"drain": "pending", "probe": "pending", "verdict": "pending"},
        }
        try:
            lease = source_maintenance.begin("sec", "operator-one-shot", 30)
            lease_token = str(lease["lease_token"])
            verdict["stages"]["drain"] = "passed"  # type: ignore[index]
            if payload.diagnostic_only:
                with source_maintenance.build(
                    "financials_diagnostic",
                    lease_token,
                ):
                    diagnostic = diagnose_company_ticker_map_request()
                verdict["stages"]["probe"] = "completed"  # type: ignore[index]
                sequence = source_maintenance.probe_endpoint_sequence()
                if sequence != ["ticker_map"]:
                    raise SourceMaintenanceBlocked(
                        f"unexpected SEC diagnostic endpoint sequence: {sequence}"
                    )
                if not diagnostic.get("valid"):
                    raise SourceMaintenanceBlocked(
                        f"SEC ticker-map diagnostic payload invalid: {diagnostic}"
                    )
                if not mark_sec_recovery_diagnostic_completed():
                    raise SourceMaintenanceBlocked(
                        "durable SEC diagnostic result could not be finalized"
                    )
                verdict.update(
                    {
                        "status": "diagnostic_ok",
                        "recovery_required": True,
                        "diagnostic": diagnostic,
                        "endpoint_sequence": sequence,
                        "artifacts_after": sec_recovery_artifact_status(configured_ticker),
                        "evidence_after": sec_recovery_file_evidence(),
                        "sec_cooldown": sec_cooldown_anchor(),
                    }
                )
                verdict["stages"]["verdict"] = "diagnostic_passed"  # type: ignore[index]
                return verdict
            if transport_override:
                with sec_recovery_cooldown_override():
                    panel = _panel_response_for_scope(
                        "us",
                        configured_ticker,
                        datetime.now(ZoneInfo("America/New_York")).date().isoformat(),
                        force_refresh=True,
                        scope="financials",
                        maintenance_token=lease_token,
                    )
            else:
                panel = _panel_response_for_scope(
                    "us",
                    configured_ticker,
                    datetime.now(ZoneInfo("America/New_York")).date().isoformat(),
                    force_refresh=True,
                    scope="financials",
                    maintenance_token=lease_token,
                )
            verdict["stages"]["probe"] = "completed"  # type: ignore[index]
            sequence = source_maintenance.probe_endpoint_sequence()
            artifacts_after = sec_recovery_artifact_status(configured_ticker)
            success_keys = {
                "source_status.financials": panel.get("source_status", {}).get("financials")
                not in {None, "empty", "unavailable", "error"},
                "statement_groups": bool(panel.get("statement_groups")),
                "statement_history_groups": bool(panel.get("statement_history_groups")),
                "markdown": bool(str(panel.get("markdown") or "").strip())
                and not str(panel.get("markdown") or "").lstrip().startswith("<"),
            }
            artifacts_ok = all(
                bool(artifacts_after.get(key))
                for key in (
                    "ticker_map_valid",
                    "aapl_cik_present",
                    "target_cik_present",
                    "submissions_valid",
                    "companyfacts_valid",
                )
            )
            if sequence != ["ticker_map", "submissions", "companyfacts"]:
                raise SourceMaintenanceBlocked(f"unexpected SEC endpoint sequence: {sequence}")
            if not all(success_keys.values()) or not artifacts_ok:
                raise SourceMaintenanceBlocked(
                    f"SEC recovery payload incomplete: keys={success_keys} artifacts={artifacts_after}"
                )
            if not source_maintenance.probe_completion_allowed("sec", lease_token):
                raise SourceMaintenanceBlocked("SEC recovery build did not finish under the active lease")
            if not mark_sec_recovery_probe_succeeded():
                raise SourceMaintenanceBlocked("durable SEC recovery gate could not be opened")
            verdict.update(
                {
                    "recovery_required": False,
                    "success_keys": success_keys,
                    "artifacts_after": artifacts_after,
                    "endpoint_sequence": sequence,
                    "evidence_after": sec_recovery_file_evidence(),
                }
            )
            verdict["stages"]["verdict"] = "passed"  # type: ignore[index]
        except SourceMaintenanceBlocked as exc:
            verdict["stages"]["verdict"] = "failed"  # type: ignore[index]
            verdict["failure"] = str(exc)
            verdict["sec_cooldown"] = sec_cooldown_anchor()
            verdict["evidence_after"] = sec_recovery_file_evidence()
            raise HTTPException(status_code=503, detail=verdict) from exc
        except Exception as exc:  # noqa: BLE001 - operator response must stay structured
            verdict["stages"]["verdict"] = "failed"  # type: ignore[index]
            verdict["failure"] = f"{type(exc).__name__}: {exc}"
            verdict["sec_cooldown"] = sec_cooldown_anchor()
            verdict["evidence_after"] = sec_recovery_file_evidence()
            raise HTTPException(status_code=503, detail=verdict) from exc
        finally:
            if lease_token:
                try:
                    source_maintenance.end(lease_token)
                except Exception as exc:  # cleanup failure must remain observable
                    logger.error("SEC recovery lease cleanup failed: %s", exc)
        verdict["status"] = "ok"
        verdict["sec_cooldown"] = sec_cooldown_anchor()
        return verdict

    @app.post("/api/ops/cftc/refresh")
    def refresh_cftc(payload: CFTCRefreshRequest) -> dict[str, object]:
        product = payload.product_code.strip().upper()
        origin = payload.origin.strip()
        if product not in {"NQ", "ES"}:
            raise HTTPException(status_code=400, detail="product_code must be NQ or ES")
        if not payload.confirm_external_contact or not origin.startswith("isolated_probe:"):
            raise HTTPException(
                status_code=403,
                detail="explicit external-contact confirmation and isolated_probe origin are required",
            )
        result = get_cftc_weekly_positioning(
            product,
            allow_refresh=True,
            refresh_origin=origin,
            reset_source_gate=payload.reset_source_gate,
        )
        if result is None:
            raise HTTPException(status_code=503, detail="CFTC refresh returned no usable data")
        publication_status = str(result.get("publication_status") or "unknown")
        return {
            "status": "ok" if publication_status == "ok" else publication_status,
            "product_code": product,
            "data": result,
        }

    # Background refresher: keep recently-requested bundles fresh on a timer so new data
    # is picked up without waiting for the next request, and always-latest consumers read
    # a freshly-kept copy. The scheduled rebuild reuses the load-or-build path with the
    # interval as max_staleness (rebuild only if the copy is older than one interval) and
    # does not re-register (eviction relies on real user access).
    if settings.auto_refresh_enabled and get_refresher() is None:
        def _scheduled_refresh(
            market: str, ticker: str, analysis_date: str, scope: str
        ) -> None:
            _load_or_build_bundle(
                market,
                ticker,
                analysis_date,
                scope=scope,
                max_staleness_seconds=settings.refresh_interval_seconds,
                register=False,
                build_origin=f"worker:scheduled-refresh:{scope}",
            )

        refresher = BundleRefresher(
            _scheduled_refresh,
            interval_seconds=settings.refresh_interval_seconds,
            active_window_seconds=settings.refresh_active_window_seconds,
            dispatch_allowed=source_maintenance.normal_build_allowed,
        )
        set_refresher(refresher)
        refresher.start()

    # 국민연금 지분공시 일별 스케줄러: 매 영업일 KRX 마감 후 / NXT 마감 후 각 1회
    # 당일 접수 지분공시 변동 브리핑 + 5%+ 보유 스냅샷 갱신.
    try:
        from .nps_scheduler import start_nps_scheduler

        start_nps_scheduler()
    except Exception as exc:  # noqa: BLE001 - 스케줄러 실패가 서비스 기동을 막지 않도록
        logger.warning("NPS scheduler start failed: %s", exc)

    # 종목 요청과 무관한 Fed 예측시장 일별 불변 스냅샷(ET 16:30, 주말 포함).
    try:
        from .prediction_market_snapshot_scheduler import (
            start_prediction_market_snapshot_scheduler,
        )

        start_prediction_market_snapshot_scheduler()
    except Exception as exc:  # noqa: BLE001 - 보조 스케줄러가 서비스 기동을 막지 않음
        logger.warning("prediction market snapshot scheduler start failed: %s", exc)

    # analyst에 노출하지 않는 KXFOMCDISSENTCOUNT ET 16:30 유동성 관측(7일 입장 게이트).
    try:
        from .fomc_dissent_observation import (
            start_fomc_dissent_observation_scheduler,
        )

        start_fomc_dissent_observation_scheduler()
    except Exception as exc:  # noqa: BLE001 - 관측 스케줄러 실패가 서비스 기동을 막지 않음
        logger.warning("FOMC dissent observation scheduler start failed: %s", exc)

    # Track 12: this service has no mandatory runtime dependency beyond its
    # process-local state (Postgres is explicitly best-effort in db.py). A DB
    # probe was rejected here because it would contradict that availability
    # contract; the API Gateway owns cross-service readiness aggregation.
    def service_health(status: str) -> dict[str, Any]:
        return {
            "status": status,
            "service": "context-service",
            "coordination_mode": "single-process",
            "worker_pid": os.getpid(),
            "data_root": str(settings.data_root),
            "bundle_ttl_seconds": settings.bundle_ttl_seconds,
        }

    @app.get("/health/live")
    def health_live() -> dict[str, Any]:
        return service_health("live")

    @app.get("/health/ready")
    def health_ready() -> dict[str, Any]:
        return service_health("ready")

    @app.get("/health")
    def health() -> dict[str, Any]:
        return service_health("ok")

    @app.get("/health/sources")
    def health_sources() -> dict[str, Any]:
        return {
            "status": "ok",
            "service": "context-service",
            "markets": _build_source_catalog(settings.bundle_ttl_seconds),
            "bundle_scopes": sorted(set(PANEL_SCOPE_TO_PANEL_KEY) | {"bundle", "info", "market", "news", "sentiment", "fundamentals"}),
            "cache_ttl_seconds": settings.bundle_ttl_seconds,
        }

    @app.get("/health/profiles")
    def health_profiles() -> dict[str, Any]:
        return {
            "status": "ok",
            "service": "context-service",
            "profiles": _build_health_profiles_payload(),
        }

    @app.get("/health/board")
    def health_board() -> dict[str, Any]:
        return _build_health_board_payload(settings)

    @app.get("/diagnostics/credential-status")
    def diagnostics_credential_status() -> dict[str, Any]:
        """Owner-sanitized status only; performs no live provider calls."""
        return credential_status()

    @app.post("/diagnostics/credentials/{credential_id}/validate")
    def diagnostics_validate_credential(credential_id: str) -> JSONResponse:
        """Run one server-fixed read-only probe; gateway operator auth is required."""
        credential_id = credential_id.strip().lower()
        probes = {
            "finnhub": validate_finnhub_credential,
            "opendart-context": validate_opendart_credential,
            "sec-client-identity": diagnose_company_ticker_map_request,
        }
        probe = probes.get(credential_id)
        if probe is None:
            return JSONResponse(
                status_code=404,
                content={"credential_id": credential_id, "result_class": "unknown"},
            )
        try:
            probe()
        except Exception:
            return JSONResponse(
                status_code=503,
                content={
                    "credential_id": credential_id,
                    "result_class": "validation_failure",
                },
            )
        return JSONResponse(
            status_code=200,
            content={"credential_id": credential_id, "result_class": "success"},
        )

    @app.get("/api/cache/instruments/{market}/{symbol}")
    def get_cached_instrument(market: str, symbol: str) -> dict[str, Any]:
        profile = db.load_instrument_profile(market, symbol)
        if profile is None:
            raise HTTPException(status_code=404, detail="instrument profile not found")
        return {"status": "ok", "profile": profile}

    @app.post("/api/cache/instruments")
    def upsert_cached_instrument(payload: InstrumentProfileRequest) -> dict[str, Any]:
        stored = db.upsert_instrument_profile(payload.model_dump(exclude_none=True))
        return {"status": "ok" if stored else "disabled", "stored": stored}

    @app.get("/api/cache/breakeven/{account_scope}/{market}/{symbol}")
    def get_cached_break_even(account_scope: str, market: str, symbol: str) -> dict[str, Any]:
        row = db.load_position_break_even(account_scope, market, symbol)
        if row is None:
            raise HTTPException(status_code=404, detail="break-even data not found")
        return {"status": "ok", "break_even": row}

    @app.post("/api/cache/breakeven")
    def upsert_cached_break_even(payload: PositionBreakEvenRequest) -> dict[str, Any]:
        stored = db.upsert_position_break_even(payload.model_dump(exclude_none=True))
        return {"status": "ok" if stored else "disabled", "stored": stored}

    @app.get("/api/context/{market}/{ticker}/bundle")
    def get_bundle(
        market: str,
        ticker: str,
        analysis_date: str = Query(..., description="YYYY-MM-DD analysis date"),
        force_refresh: bool = Query(False),
        scope: str = Query("bundle"),
        consumer: str | None = Query(
            None,
            description="Pass 'tradingagents' to force a freshly scraped response.",
        ),
        max_staleness_seconds: int | None = Query(
            None,
            description=(
                "Serve cached only if newer than this many seconds, else rebuild. "
                "Always-latest consumers (TradingAgents) pass a small value."
            ),
        ),
    ) -> dict[str, Any]:
        try:
            bundle = _load_or_build_bundle(
                _normalize_market(market),
                _normalize_ticker(ticker),
                analysis_date,
                force_refresh=force_refresh,
                scope=_normalize_scope(scope),
                max_staleness_seconds=max_staleness_seconds,
                consumer=consumer,
                build_origin=(
                    f"route:bundle:{_normalize_scope(scope)}:consumer="
                    f"{(consumer or 'interactive').strip().lower()}"
                ),
            )
        except HTTPException:
            raise
        except SourceMaintenanceBlocked:
            raise
        except Exception as exc:
            raise HTTPException(status_code=502, detail=str(exc)) from exc
        return bundle

    @app.get("/api/context/{market}/{ticker}/updates")
    def get_updates(
        market: str,
        ticker: str,
        analysis_date: str = Query(..., description="YYYY-MM-DD analysis date"),
        since: str | None = Query(
            None, description="ISO generated_at the client last displayed"
        ),
        scope: str = Query("bundle"),
    ) -> dict[str, Any]:
        """Lightweight poll: returns the latest stored revision's generated_at and, when
        it is newer than `since`, the bundle itself — so a client surfaces new data as the
        background refresher produces it. Does not build (the regular bundle request does);
        registers the ticker so polling alone keeps it warm."""
        normalized_market = _normalize_market(market)
        normalized_ticker = _normalize_ticker(ticker)
        normalized_scope = _normalize_scope(scope)
        cache_ticker = _canonical_cache_ticker(normalized_market, normalized_ticker)
        refresher = get_refresher()
        if refresher is not None and source_maintenance.registration_allowed():
            refresher.register(
                normalized_market, cache_ticker, analysis_date, normalized_scope
            )
        latest = load_latest_bundle(
            normalized_market,
            cache_ticker,
            ttl_seconds=365 * 24 * 60 * 60,
            scope=normalized_scope,
        )
        if latest is None:
            return {"has_update": False, "generated_at": None}
        generated_at = latest.get("generated_at")
        has_update = (
            since is None or generated_at is None or str(generated_at) > str(since)
        )
        result: dict[str, Any] = {
            "has_update": has_update,
            "generated_at": generated_at,
        }
        if has_update:
            result["bundle"] = _apply_requested_ticker_alias(
                _with_bundle_defaults(
                    latest,
                    cache_ttl_seconds=settings.bundle_ttl_seconds,
                    scope=normalized_scope,
                ),
                normalized_ticker,
            )
        return result

    @app.get("/api/context/{market}/{ticker}/headlines")
    def get_headlines(
        market: str,
        ticker: str,
        analysis_date: str = Query(..., description="YYYY-MM-DD analysis date"),
        force_refresh: bool = Query(False),
    ) -> dict[str, Any]:
        return _panel_response_for_scope(
            market,
            ticker,
            analysis_date,
            force_refresh=force_refresh,
            scope="headlines",
        )

    @app.get("/api/context/{market}/{ticker}/community")
    def get_community(
        market: str,
        ticker: str,
        analysis_date: str = Query(..., description="YYYY-MM-DD analysis date"),
        force_refresh: bool = Query(False),
    ) -> dict[str, Any]:
        return _panel_response_for_scope(
            market,
            ticker,
            analysis_date,
            force_refresh=force_refresh,
            scope="community",
        )

    @app.get("/api/context/{market}/{ticker}/financials")
    def get_financials(
        market: str,
        ticker: str,
        analysis_date: str = Query(..., description="YYYY-MM-DD analysis date"),
        force_refresh: bool = Query(False),
    ) -> dict[str, Any]:
        return _panel_response_for_scope(
            market,
            ticker,
            analysis_date,
            force_refresh=force_refresh,
            scope="financials",
        )

    @app.get("/api/context/{market}/{ticker}/reports")
    def get_reports(
        market: str,
        ticker: str,
        analysis_date: str = Query(..., description="YYYY-MM-DD analysis date"),
        force_refresh: bool = Query(False),
    ) -> dict[str, Any]:
        return _panel_response_for_scope(
            market,
            ticker,
            analysis_date,
            force_refresh=force_refresh,
            scope="reports",
        )

    @app.get("/api/context/{market}/{ticker}/official")
    def get_official(
        market: str,
        ticker: str,
        analysis_date: str = Query(..., description="YYYY-MM-DD analysis date"),
        force_refresh: bool = Query(False),
    ) -> dict[str, Any]:
        return _panel_response_for_scope(
            market,
            ticker,
            analysis_date,
            force_refresh=force_refresh,
            scope="official",
        )

    @app.get("/api/context/{market}/{ticker}/company-overview")
    def get_company_overview(
        market: str,
        ticker: str,
        analysis_date: str = Query(..., description="YYYY-MM-DD analysis date"),
        force_refresh: bool = Query(False),
    ) -> dict[str, Any]:
        return _panel_response_for_scope(
            market,
            ticker,
            analysis_date,
            force_refresh=force_refresh,
            scope="company_overview",
        )

    @app.get("/sources/{market}/{ticker}/{source_scope}")
    def get_source_alias(
        market: str,
        ticker: str,
        source_scope: str,
        analysis_date: str = Query(..., description="YYYY-MM-DD analysis date"),
        force_refresh: bool = Query(False),
    ) -> dict[str, Any]:
        scope = _normalize_scope(source_scope)
        if scope not in PANEL_SCOPE_TO_PANEL_KEY:
            raise HTTPException(status_code=400, detail="unsupported source scope")
        return _panel_response_for_scope(
            market,
            ticker,
            analysis_date,
            force_refresh=force_refresh,
            scope=scope,
        )

    @app.post("/api/context/{market}/{ticker}/refresh")
    def refresh_bundle(
        market: str,
        ticker: str,
        analysis_date: str = Query(..., description="YYYY-MM-DD analysis date"),
        scope: str = Query("bundle"),
        consumer: str | None = Query(None),
    ) -> dict[str, Any]:
        try:
            bundle = _load_or_build_bundle(
                _normalize_market(market),
                _normalize_ticker(ticker),
                analysis_date,
                force_refresh=True,
                scope=_normalize_scope(scope),
                consumer=consumer,
                build_origin=(
                    f"route:refresh:{_normalize_scope(scope)}:consumer="
                    f"{(consumer or 'interactive').strip().lower()}"
                ),
            )
        except HTTPException:
            raise
        except SourceMaintenanceBlocked:
            raise
        except Exception as exc:
            raise HTTPException(status_code=502, detail=str(exc)) from exc
        return bundle

    @app.post("/api/context/{market}/{ticker}/prefetch")
    def prefetch_context(
        market: str,
        ticker: str,
        payload: PrefetchRequest,
        analysis_date: str = Query(..., description="YYYY-MM-DD analysis date"),
    ) -> dict[str, Any]:
        try:
            return _prefetch_scopes(
                market,
                ticker,
                analysis_date,
                scopes=payload.scopes,
                force_refresh=payload.force_refresh,
            )
        except HTTPException:
            raise
        except Exception as exc:
            raise HTTPException(status_code=502, detail=str(exc)) from exc

    # ------------------------------------------------------------------
    # 국민연금(NPS) 지분공시 — 5%+ 보유 현황 + 일별 변동 브리핑
    # ------------------------------------------------------------------
    @app.get("/api/nps/holdings")
    def nps_holdings() -> dict[str, Any]:
        from . import nps_store

        try:
            data = nps_store.get_holdings()
            return {"status": "success", "data": data}
        except Exception as exc:  # noqa: BLE001
            raise HTTPException(status_code=502, detail=str(exc)) from exc

    @app.get("/api/nps/briefing")
    def nps_briefing() -> dict[str, Any]:
        from . import nps_store

        try:
            latest = nps_store.get_briefing()
            return {
                "status": "success",
                "data": {
                    "latest": latest,
                    "last_change": nps_store.get_last_change_briefing(),
                    "recent": nps_store.list_recent_briefings(),
                },
            }
        except Exception as exc:  # noqa: BLE001
            raise HTTPException(status_code=502, detail=str(exc)) from exc

    @app.post("/api/nps/refresh")
    def nps_refresh(session: str = Query("", description="'KRX'|'NXT' 지정 시 해당 세션 브리핑까지 재계산")) -> dict[str, Any]:
        from . import nps_store

        try:
            if session.upper() in {"KRX", "NXT"}:
                briefing = nps_store.run_daily_briefing(session.upper())
                return {"status": "success", "data": {"briefing": briefing}}
            holdings = nps_store.refresh_holdings()
            return {"status": "success", "data": {"holdings": holdings}}
        except Exception as exc:  # noqa: BLE001
            raise HTTPException(status_code=502, detail=str(exc)) from exc

    return app


app = create_app()


def main() -> None:
    import uvicorn

    settings = get_settings()
    uvicorn.run(
        "service.app:app",
        host=settings.host,
        port=settings.port,
        reload=False,
        workers=1,
    )
