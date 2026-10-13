"""Fed 예측시장 dual-venue 집계기.

Kalshi를 우선 venue로 사용하되 기존 Polymarket Gamma/CLOB 파서와 fixture를 보존한다.
양 venue의 원값·출처·수집시각은 함께 내보낸다. cross-venue 숫자는 수집 시차, 양방향
호가, 유동성, 정산 기준을 모두 기계 검증한 경우에만 품질 필드와 같은 객체에 넣는다.
"""

from __future__ import annotations

import hashlib
import json
import logging
import math
import re
import threading
import time
from collections.abc import Iterable
from datetime import UTC, datetime
from decimal import Decimal
from typing import Any, Literal, TypeAlias
from zoneinfo import ZoneInfo

import requests

from service.config import get_settings
from service.fomc_dissent_observation import fetch_fomc_dissent_analyst_topic

from ..common import SourceBlockResult
from . import prediction_markets_kalshi as kalshi
from ._clock import KST
from .source_cache import source_response_cache

logger = logging.getLogger(__name__)


GAMMA_SEARCH_URL = "https://gamma-api.polymarket.com/public-search"
CLOB_MIDPOINTS_URL = "https://clob.polymarket.com/midpoints"
ET = ZoneInfo("America/New_York")
_TIMEOUT_SECONDS = 12
_LIMIT_PER_TYPE = 20
_MAX_PAGES = 3
_MAX_TRANSIENT_ATTEMPTS = 3
_TRANSIENT_BACKOFF_SECONDS = (0.25, 0.5)
_POLYMARKET_451_TTL_SECONDS = 24 * 60 * 60
_GAMMA_MAX_BBO_SPREAD = 0.10
_MAX_PAIRED_FETCH_DELTA_SECONDS = 60
_TOPICS = {
    "next_fomc": ("Fed Decision", "차기 FOMC 결정"),
    "annual_cuts": ("Fed rate cuts", "연간 연준 인하 횟수"),
}

_POLYMARKET_CIRCUIT_CONDITION = threading.Condition()
_POLYMARKET_BLOCKED_UNTIL = 0.0
_POLYMARKET_RECOVERY_INFLIGHT = False
_GAMMA_CIRCUIT_CONDITION = threading.Condition()
_GAMMA_BLOCKED_UNTIL = 0.0
_GAMMA_RECOVERY_INFLIGHT = False

_SelectionStatus: TypeAlias = Literal["ok", "empty", "search_truncated", "refresh_required"]


class PolymarketError(RuntimeError):
    retryable = False


class PolymarketLegalRestrictionError(PolymarketError):
    retryable = False


class PolymarketTransientError(PolymarketError):
    retryable = True


class _FetchedPages(list[dict[str, Any]]):
    def __init__(self, pages: Iterable[dict[str, Any]], fetched_at: str):
        super().__init__(pages)
        self.fetched_at = fetched_at


def _utc_now() -> datetime:
    return datetime.now(UTC)


def _iso_utc(value: datetime) -> str:
    current = value.replace(tzinfo=UTC) if value.tzinfo is None else value.astimezone(UTC)
    return current.replace(microsecond=0).isoformat().replace("+00:00", "Z")


def _now(value: datetime | None) -> datetime:
    current = value or _utc_now()
    return current.replace(tzinfo=UTC) if current.tzinfo is None else current.astimezone(UTC)


def _market_today(market: str, now: datetime) -> str:
    zone = KST if market.lower() == "kr" else ET
    return now.astimezone(zone).date().isoformat()


def _date_guard(market: str, analysis_date: str, now: datetime) -> str | None:
    today = _market_today(market, now)
    if analysis_date < today:
        return "historical_unavailable"
    if analysis_date > today:
        return "future_unavailable"
    return None


def _json_list(value: Any) -> list[Any]:
    if isinstance(value, list):
        return value
    try:
        parsed = json.loads(value)
    except (TypeError, ValueError):
        return []
    return parsed if isinstance(parsed, list) else []


def _reset_polymarket_circuit_for_tests() -> None:
    global _POLYMARKET_BLOCKED_UNTIL, _POLYMARKET_RECOVERY_INFLIGHT
    global _GAMMA_BLOCKED_UNTIL, _GAMMA_RECOVERY_INFLIGHT
    with _POLYMARKET_CIRCUIT_CONDITION:
        _POLYMARKET_BLOCKED_UNTIL = 0.0
        _POLYMARKET_RECOVERY_INFLIGHT = False
        _POLYMARKET_CIRCUIT_CONDITION.notify_all()
    with _GAMMA_CIRCUIT_CONDITION:
        _GAMMA_BLOCKED_UNTIL = 0.0
        _GAMMA_RECOVERY_INFLIGHT = False
        _GAMMA_CIRCUIT_CONDITION.notify_all()


def _enter_polymarket_request() -> bool:
    """451 만료 직후에는 프로세스 전체에서 recovery probe 하나만 통과시킨다."""
    global _POLYMARKET_RECOVERY_INFLIGHT
    with _POLYMARKET_CIRCUIT_CONDITION:
        while True:
            if _POLYMARKET_BLOCKED_UNTIL <= 0:
                return False
            remaining = _POLYMARKET_BLOCKED_UNTIL - time.monotonic()
            if remaining > 0:
                raise PolymarketLegalRestrictionError(
                    f"Polymarket legal 451 circuit active ({remaining:.0f}s remaining)"
                )
            if not _POLYMARKET_RECOVERY_INFLIGHT:
                _POLYMARKET_RECOVERY_INFLIGHT = True
                logger.warning("Polymarket 451 recovery probe started after circuit expiry")
                return True
            _POLYMARKET_CIRCUIT_CONDITION.wait()


def _finish_polymarket_recovery(*, succeeded: bool) -> None:
    global _POLYMARKET_BLOCKED_UNTIL, _POLYMARKET_RECOVERY_INFLIGHT
    with _POLYMARKET_CIRCUIT_CONDITION:
        if succeeded:
            _POLYMARKET_BLOCKED_UNTIL = 0.0
            logger.info("Polymarket 451 recovery probe succeeded; circuit closed")
        _POLYMARKET_RECOVERY_INFLIGHT = False
        _POLYMARKET_CIRCUIT_CONDITION.notify_all()


def _open_polymarket_451_circuit(*, recovery_probe: bool) -> None:
    global _POLYMARKET_BLOCKED_UNTIL, _POLYMARKET_RECOVERY_INFLIGHT
    with _POLYMARKET_CIRCUIT_CONDITION:
        _POLYMARKET_BLOCKED_UNTIL = max(
            _POLYMARKET_BLOCKED_UNTIL,
            time.monotonic() + _POLYMARKET_451_TTL_SECONDS,
        )
        _POLYMARKET_RECOVERY_INFLIGHT = False
        _POLYMARKET_CIRCUIT_CONDITION.notify_all()
    if recovery_probe:
        logger.warning(
            "Polymarket 451 recovery probe received HTTP 451; circuit reopened for %ss",
            _POLYMARKET_451_TTL_SECONDS,
        )
    else:
        logger.warning(
            "Polymarket HTTP 451 detected; circuit opened for %ss",
            _POLYMARKET_451_TTL_SECONDS,
        )


def _transient_request(
    method: str,
    url: str,
    *,
    source_label: str,
    **kwargs: Any,
) -> requests.Response:
    """Transient retry without touching the CLOB legal circuit."""

    requester = requests.get if method == "GET" else requests.post
    last_error: Exception | None = None
    for attempt in range(_MAX_TRANSIENT_ATTEMPTS):
        try:
            response = requester(url, **kwargs)
        except (requests.RequestException, TimeoutError) as exc:
            last_error = exc
        else:
            if response.status_code == 451:
                body = str(getattr(response, "text", "") or "").strip()
                raise PolymarketLegalRestrictionError(
                    f"{source_label} legal restriction (HTTP 451)"
                    f"{': ' + body[:180] if body else ''}"
                )
            if response.status_code != 429 and response.status_code < 500:
                response.raise_for_status()
                return response
            last_error = PolymarketTransientError(
                f"{source_label} transient HTTP {response.status_code}"
            )
        if attempt + 1 < _MAX_TRANSIENT_ATTEMPTS:
            time.sleep(
                _TRANSIENT_BACKOFF_SECONDS[
                    min(attempt, len(_TRANSIENT_BACKOFF_SECONDS) - 1)
                ]
            )
    if isinstance(last_error, PolymarketTransientError):
        raise last_error
    raise PolymarketTransientError(
        f"{source_label} request failed after {_MAX_TRANSIENT_ATTEMPTS} attempts: {last_error}"
    )


def _enter_gamma_request() -> bool:
    global _GAMMA_RECOVERY_INFLIGHT
    with _GAMMA_CIRCUIT_CONDITION:
        while True:
            if _GAMMA_BLOCKED_UNTIL <= 0:
                return False
            remaining = _GAMMA_BLOCKED_UNTIL - time.monotonic()
            if remaining > 0:
                raise PolymarketLegalRestrictionError(
                    f"Polymarket Gamma legal 451 circuit active ({remaining:.0f}s remaining)"
                )
            if not _GAMMA_RECOVERY_INFLIGHT:
                _GAMMA_RECOVERY_INFLIGHT = True
                return True
            _GAMMA_CIRCUIT_CONDITION.wait()


def _finish_gamma_recovery(*, succeeded: bool) -> None:
    global _GAMMA_BLOCKED_UNTIL, _GAMMA_RECOVERY_INFLIGHT
    with _GAMMA_CIRCUIT_CONDITION:
        if succeeded:
            _GAMMA_BLOCKED_UNTIL = 0.0
        _GAMMA_RECOVERY_INFLIGHT = False
        _GAMMA_CIRCUIT_CONDITION.notify_all()


def _open_gamma_451_circuit() -> None:
    global _GAMMA_BLOCKED_UNTIL, _GAMMA_RECOVERY_INFLIGHT
    with _GAMMA_CIRCUIT_CONDITION:
        _GAMMA_BLOCKED_UNTIL = max(
            _GAMMA_BLOCKED_UNTIL,
            time.monotonic() + _POLYMARKET_451_TTL_SECONDS,
        )
        _GAMMA_RECOVERY_INFLIGHT = False
        _GAMMA_CIRCUIT_CONDITION.notify_all()


def _gamma_request(url: str, **kwargs: Any) -> requests.Response:
    recovery_probe = _enter_gamma_request()
    try:
        try:
            response = _transient_request(
                "GET", url, source_label="Polymarket Gamma", **kwargs
            )
        except PolymarketLegalRestrictionError:
            _open_gamma_451_circuit()
            recovery_probe = False
            raise
        if recovery_probe:
            _finish_gamma_recovery(succeeded=True)
            recovery_probe = False
        return response
    finally:
        if recovery_probe:
            _finish_gamma_recovery(succeeded=False)


def _polymarket_request(method: str, url: str, **kwargs: Any) -> requests.Response:
    """CLOB-only legal circuit. Gamma must never enter this admission path."""

    if not url.startswith("https://clob.polymarket.com/"):
        raise ValueError("Polymarket legal circuit is reserved for the CLOB host")
    recovery_probe = _enter_polymarket_request()
    last_error: Exception | None = None
    requester = requests.get if method == "GET" else requests.post
    try:
        for attempt in range(_MAX_TRANSIENT_ATTEMPTS):
            try:
                response = requester(url, **kwargs)
            except (requests.RequestException, TimeoutError) as exc:
                last_error = exc
            else:
                if response.status_code == 451:
                    was_recovery_probe = recovery_probe
                    _open_polymarket_451_circuit(
                        recovery_probe=was_recovery_probe,
                    )
                    recovery_probe = False
                    body = str(getattr(response, "text", "") or "").strip()
                    raise PolymarketLegalRestrictionError(
                        f"Polymarket unavailable by legal restriction (HTTP 451){': ' + body[:180] if body else ''}"
                    )
                if response.status_code != 429 and response.status_code < 500:
                    response.raise_for_status()
                    if recovery_probe:
                        _finish_polymarket_recovery(succeeded=True)
                        recovery_probe = False
                    return response
                last_error = PolymarketTransientError(f"Polymarket transient HTTP {response.status_code}")
            if attempt + 1 < _MAX_TRANSIENT_ATTEMPTS:
                time.sleep(_TRANSIENT_BACKOFF_SECONDS[min(attempt, len(_TRANSIENT_BACKOFF_SECONDS) - 1)])
        if isinstance(last_error, PolymarketTransientError):
            raise last_error
        raise PolymarketTransientError(
            f"Polymarket request failed after {_MAX_TRANSIENT_ATTEMPTS} attempts: {last_error}"
        )
    finally:
        if recovery_probe:
            _finish_polymarket_recovery(succeeded=False)


def _fetch_gamma_pages(
    query: str,
    topic: str,
    year: int,
    now: datetime,
    *,
    force_refresh: bool,
) -> _FetchedPages:
    key = ("gamma_public_search", topic, query, _LIMIT_PER_TYPE, _MAX_PAGES)

    def load() -> _FetchedPages:
        pages: list[dict[str, Any]] = []
        for page in range(1, _MAX_PAGES + 1):
            response = _gamma_request(
                GAMMA_SEARCH_URL,
                params={"q": query, "limit_per_type": _LIMIT_PER_TYPE, "page": page},
                timeout=_TIMEOUT_SECONDS,
            )
            payload = response.json()
            if not isinstance(payload, dict):
                raise ValueError("Gamma public-search returned a non-object payload")
            pages.append(payload)
            if any(
                isinstance(event, dict) and _valid_event(event, topic, year, now)
                for event in (payload.get("events") or [])
            ):
                break
            pagination = payload.get("pagination") or {}
            if not pagination.get("hasMore"):
                break
        return _FetchedPages(pages, _iso_utc(_utc_now()))

    return source_response_cache.get_or_load(
        key,
        load,
        ttl_seconds=get_settings().bundle_ttl_seconds,
        force_refresh=force_refresh,
    )


def _parse_end_date(event: dict[str, Any]) -> datetime | None:
    raw = str(event.get("endDate") or "")
    if not raw:
        return None
    try:
        parsed = datetime.fromisoformat(raw.replace("Z", "+00:00"))
    except ValueError:
        return None
    return parsed.replace(tzinfo=UTC) if parsed.tzinfo is None else parsed.astimezone(UTC)


def _valid_event(event: dict[str, Any], topic: str, year: int, now: datetime) -> bool:
    title = str(event.get("title") or event.get("question") or "")
    lowered = title.lower()
    fed = any(token in lowered for token in ("fed", "fomc", "federal reserve"))
    if not fed:
        return False
    if topic == "next_fomc" and not any(token in lowered for token in ("decision", "meeting", "rate")):
        return False
    if topic == "annual_cuts" and ("cut" not in lowered or str(year) not in lowered):
        return False
    end = _parse_end_date(event)
    return bool(
        event.get("closed") is False
        and event.get("archived") is False
        and event.get("active") is True
        and end is not None
        and end > now
    )


def _choose_event(
    pages: list[dict[str, Any]],
    topic: str,
    year: int,
    now: datetime,
) -> tuple[dict[str, Any] | None, _SelectionStatus]:
    candidates = [
        event
        for page in pages
        for event in (page.get("events") or [])
        if isinstance(event, dict) and _valid_event(event, topic, year, now)
    ]
    if candidates:
        return min(candidates, key=lambda event: _parse_end_date(event) or datetime.max.replace(tzinfo=UTC)), "ok"
    last = pages[-1] if pages else {}
    has_more = bool((last.get("pagination") or {}).get("hasMore"))
    if has_more and len(pages) < _MAX_PAGES:
        # 외부 TopicStatus가 아니라, 후보가 만료된 조기종료 캐시를 새로 읽으라는 내부 신호다.
        return None, "refresh_required"
    return None, "search_truncated" if len(pages) >= _MAX_PAGES and has_more else "empty"


def _parse_polymarket_market(
    market: dict[str, Any],
    raw_index: int,
) -> tuple[dict[str, Any] | None, dict[str, str] | None]:
    market_ref = str(market.get("id") or f"raw_index:{raw_index}")
    label = str(market.get("groupItemTitle") or market.get("question") or market_ref)
    outcomes = _json_list(market.get("outcomes"))
    prices = _json_list(market.get("outcomePrices"))
    tokens = _json_list(market.get("clobTokenIds"))
    if not outcomes or len(outcomes) != len(prices):
        return None, {"market_ref": market_ref, "label": label, "reason": "malformed_mapping"}
    try:
        yes_index = next(index for index, outcome in enumerate(outcomes) if str(outcome).strip().lower() == "yes")
    except StopIteration:
        return None, {"market_ref": market_ref, "label": label, "reason": "malformed_mapping"}

    def probability_value(name: str) -> float | None:
        try:
            value = float(market.get(name))
        except (TypeError, ValueError):
            return None
        return value if math.isfinite(value) and 0 <= value <= 1 else None

    try:
        probability = float(prices[yes_index])
    except (TypeError, ValueError, IndexError):
        probability = None
    if probability is not None and (not math.isfinite(probability) or not 0 <= probability <= 1):
        probability = None
    token_id = str(tokens[yes_index]) if yes_index < len(tokens) else ""
    best_bid = probability_value("bestBid")
    best_ask = probability_value("bestAsk")
    last_trade = probability_value("lastTradePrice")
    bbo_spread = (
        best_ask - best_bid
        if best_bid is not None and best_ask is not None and best_bid <= best_ask
        else None
    )
    if bbo_spread is not None and bbo_spread <= _GAMMA_MAX_BBO_SPREAD:
        derived_probability = (best_bid + best_ask) / 2.0
        gamma_price_source = "gamma_bbo_mid"
    elif last_trade is not None:
        derived_probability = last_trade
        gamma_price_source = "gamma_last_trade"
    elif probability is not None:
        derived_probability = probability
        gamma_price_source = "gamma_outcome_price"
    else:
        return None, {"market_ref": market_ref, "label": label, "reason": "invalid_price"}
    return {
        "market_ref": market_ref,
        "market_id": str(market.get("id") or ""),
        "label": label,
        "question": str(market.get("question") or ""),
        "token_id": token_id,
        "gamma_probability": probability,
        "gamma_derived_probability": derived_probability,
        "gamma_price_source": gamma_price_source,
        "gamma_quality": {
            "source": gamma_price_source,
            "best_bid": best_bid,
            "best_ask": best_ask,
            "last_trade": last_trade,
            "two_sided": gamma_price_source == "gamma_bbo_mid",
            "spread_abs": bbo_spread,
            "spread_limit": _GAMMA_MAX_BBO_SPREAD,
            "liquidity": market.get("liquidityNum") or market.get("liquidity"),
            "derived": True,
        },
        "spread": market.get("spread"),
        "liquidity": market.get("liquidityNum") or market.get("liquidity"),
        "volume_24h": market.get("volume24hr"),
    }, None


def _scenario_from_market(market: dict[str, Any]) -> dict[str, Any] | None:
    scenario, _missing = _parse_polymarket_market(market, 0)
    return scenario


def _midpoint_map(payload: Any) -> dict[str, float]:
    def midpoint_value(item: Any) -> Any:
        if not isinstance(item, dict):
            return item
        return next(
            (
                item.get(key)
                for key in ("mid", "midpoint", "price")
                if item.get(key) is not None
            ),
            None,
        )

    resolved: dict[str, float] = {}
    if isinstance(payload, dict):
        iterable = payload.items()
    elif isinstance(payload, list):
        iterable = []
        for item in payload:
            if isinstance(item, dict):
                token = item.get("token_id") or item.get("asset_id")
                value = midpoint_value(item)
                iterable.append((token, value))
    else:
        iterable = []
    for token, raw in iterable:
        raw = midpoint_value(raw)
        try:
            value = float(raw)
        except (TypeError, ValueError):
            continue
        if math.isfinite(value) and 0 <= value <= 1:
            resolved[str(token)] = value
    return resolved


def _fetch_midpoints(
    event_id: str,
    token_ids: list[str],
    *,
    force_refresh: bool,
) -> tuple[dict[str, float], Any, str]:
    token_hash = hashlib.sha256("\0".join(sorted(token_ids)).encode()).hexdigest()
    key = ("clob_midpoints", event_id, token_hash)

    def load() -> dict[str, Any]:
        response = _polymarket_request(
            "POST",
            CLOB_MIDPOINTS_URL,
            json=[{"token_id": token_id} for token_id in token_ids],
            timeout=_TIMEOUT_SECONDS,
        )
        return {"payload": response.json(), "fetched_at": _iso_utc(_utc_now())}

    raw = source_response_cache.get_or_load(
        key,
        load,
        ttl_seconds=get_settings().bundle_ttl_seconds,
        force_refresh=force_refresh,
    )
    return _midpoint_map(raw.get("payload")), raw.get("payload"), str(raw.get("fetched_at"))


def _polymarket_error_result(label: str, exc: Exception) -> dict[str, Any]:
    legal = isinstance(exc, PolymarketLegalRestrictionError)
    return {
        "venue": "polymarket",
        "status": "unavailable",
        "price_source": None,
        "degraded_price": False,
        "retryable": bool(getattr(exc, "retryable", isinstance(exc, (requests.RequestException, TimeoutError)))) and not legal,
        "block": f"- 상태: unavailable ({type(exc).__name__}: {exc})",
        "fetched_at": None,
        "raw": {"gamma_pages": None, "clob_midpoints": None},
        "parsed_result": None,
        "error": {
            "kind": type(exc).__name__,
            "message": str(exc),
            "legal_restriction": legal,
        },
        "circuits": {
            "gamma": {
                "status": "legal_restriction" if legal else "unavailable",
                "circuit": "independent",
            },
            "clob": {"status": "not_attempted", "optional_quality_path": True},
        },
    }


def _polymarket_topic_result(
    topic: str,
    analysis_date: str,
    now: datetime,
    *,
    force_refresh: bool,
) -> dict[str, Any]:
    query, label = _TOPICS[topic]
    year = int(analysis_date[:4])
    try:
        pages = _fetch_gamma_pages(query, topic, year, now, force_refresh=force_refresh)
        event, selection_status = _choose_event(pages, topic, year, now)
        if event is None and selection_status == "refresh_required":
            pages = _fetch_gamma_pages(query, topic, year, now, force_refresh=True)
            event, selection_status = _choose_event(pages, topic, year, now)
    except Exception as exc:
        return _polymarket_error_result(label, exc)
    if event is None:
        reason = "조건에 맞는 시장 없음" if selection_status == "empty" else "검색 3페이지 상한 도달"
        return {
            "venue": "polymarket",
            "status": selection_status,
            "price_source": None,
            "degraded_price": False,
            "retryable": selection_status == "search_truncated",
            "block": f"- 상태: {selection_status} ({reason})",
            "fetched_at": pages.fetched_at,
            "raw": {"gamma_pages": pages, "clob_midpoints": None},
            "parsed_result": None,
            "error": None,
        }

    markets = event.get("markets") if isinstance(event.get("markets"), list) else []
    scenarios: list[dict[str, Any]] = []
    missing: list[dict[str, str]] = []
    for raw_index, market in enumerate(markets):
        if not isinstance(market, dict):
            missing.append(
                {"market_ref": f"raw_index:{raw_index}", "label": f"raw_index:{raw_index}", "reason": "malformed_mapping"}
            )
            continue
        scenario, missing_item = _parse_polymarket_market(market, raw_index)
        if scenario is not None:
            scenarios.append(scenario)
        if missing_item is not None:
            missing.append(missing_item)
    if not scenarios:
        return {
            "venue": "polymarket",
            "status": "unavailable",
            "price_source": None,
            "degraded_price": False,
            "retryable": True,
            "market_found": True,
            "block": "- 상태: unavailable (유효한 outcomes/prices/token 매핑 없음)",
            "fetched_at": pages.fetched_at,
            "raw": {"gamma_pages": pages, "clob_midpoints": None},
            "parsed_result": {"event_id": str(event.get("id") or ""), "scenarios": [], "missing_scenarios": missing},
            "error": {"kind": "ParseError", "message": "all event markets were invalid"},
        }

    token_ids = [scenario["token_id"] for scenario in scenarios if scenario["token_id"]]
    clob_raw: Any = None
    clob_error: dict[str, Any] | None = None
    clob_fetched_at: str | None = None
    try:
        if len(token_ids) != len(scenarios):
            midpoints, use_clob = {}, False
            clob_error = {
                "kind": "ClobTokenMappingUnavailable",
                "message": "one or more event tokens were missing; Gamma prices remain usable",
                "optional_quality_path": True,
            }
        else:
            midpoints, clob_raw, clob_fetched_at = _fetch_midpoints(
                str(event.get("id") or ""),
                token_ids,
                force_refresh=force_refresh,
            )
            use_clob = all(token in midpoints for token in token_ids)
            if not use_clob:
                clob_error = {
                    "kind": "ClobPartialResponse",
                    "message": "one or more event tokens were missing; the whole event uses Gamma prices",
                    "optional_quality_path": True,
                }
    except Exception as exc:
        midpoints, use_clob = {}, False
        clob_error = {
            "kind": type(exc).__name__,
            "message": str(exc),
            "legal_restriction": isinstance(exc, PolymarketLegalRestrictionError),
            "optional_quality_path": True,
        }
    # Event-level compatibility label stays stable; scenario-level source carries
    # the exact BBO/last/outcome quality.
    price_source = "clob" if use_clob else "gamma_only"
    for scenario in scenarios:
        scenario["probability"] = (
            midpoints[scenario["token_id"]]
            if use_clob
            else scenario["gamma_derived_probability"]
        )
        scenario["price_source"] = (
            "clob_bbo" if use_clob else scenario["gamma_price_source"]
        )
        if use_clob:
            scenario["gamma_clob_difference"] = scenario["probability"] - scenario["gamma_probability"]

    fetched_times = [pages.fetched_at]
    if use_clob and clob_fetched_at:
        fetched_times.append(clob_fetched_at)
    fetched_at = min(fetched_times)
    status = "incomplete" if missing else "ok"
    title = str(event.get("title") or event.get("question") or label)
    lines = [f"- 이벤트: {title}", f"- 상태: {status} · 가격 출처: {price_source}"]
    if missing:
        lines.append("- 경고: 불완전 분포 — 아래 누락을 확인하고 남은 값을 전체 분포로 해석하지 마십시오.")
        for item in missing:
            lines.append(f"- 누락: {item['label']} [{item['market_ref']}] ({item['reason']})")
    for scenario in scenarios:
        difference = scenario.get("gamma_clob_difference")
        diff_text = "" if difference in (None, 0) else f" (Gamma 대비 {difference:+.4f})"
        source_note = " · Gamma public index" if not use_clob else ""
        lines.append(
            f"- {scenario['label']}: {scenario['probability']:.4f}{diff_text}"
            f" · source={scenario['price_source']}{source_note}"
        )
    probability_sum = None
    residual = None
    if not missing:
        probability_sum = sum(float(scenario["probability"]) for scenario in scenarios)
        residual = probability_sum - 1.0
        lines += [
            f"- 확률 합계(비정규화): {probability_sum:.4f}",
            f"- 1.0 대비 잔차: {residual:+.4f}",
            "- 호가구간 잔차 판정: deferred_missing_two_sided_interval",
        ]
    else:
        lines.append("- 합계·잔차: 계산 안 함")
    parsed = {
        "event_id": str(event.get("id") or ""),
        "event_title": title,
        "scheduled_end_at": event.get("endDate"),
        "scenarios": scenarios,
        "missing_scenarios": missing,
        "probability_sum": probability_sum,
        "residual": residual,
        "residual_state": "deferred_missing_two_sided_interval" if not missing else None,
        "settlement": {
            "venue": "polymarket",
            "event_ref": str(event.get("id") or event.get("slug") or ""),
            "scheduled_end_at": event.get("endDate"),
            "rule_texts": [
                text
                for text in (
                    str(event.get("resolutionSource") or "").strip(),
                    str(event.get("description") or "").strip(),
                )
                if text
            ],
        },
    }
    # Gamma is a public index/derived path even when it exposes two-sided BBO.
    degraded = not use_clob
    clob_retryable = bool(
        clob_error
        and not clob_error.get("legal_restriction")
        and clob_error.get("kind") in {"ClobPartialResponse", "PolymarketTransientError"}
    )
    return {
        "venue": "polymarket",
        "status": status,
        "price_source": price_source,
        "degraded_price": degraded,
        "retryable": status == "incomplete" or clob_retryable,
        "market_found": True,
        "block": "\n".join(lines),
        "fetched_at": fetched_at,
        "scheduled_end_at": event.get("endDate"),
        "raw": {"gamma_pages": pages, "clob_midpoints": clob_raw},
        "parsed_result": parsed,
        "error": clob_error,
        "circuits": {
            "gamma": {"status": "ok", "circuit": "independent"},
            "clob": {
                "status": (
                    "ok"
                    if use_clob
                    else (
                        "legal_restriction"
                        if clob_error and clob_error.get("legal_restriction")
                        else "unavailable"
                    )
                ),
                "optional_quality_path": True,
            },
        },
    }


def _has_usable_scenarios(result: dict[str, Any]) -> bool:
    parsed = result.get("parsed_result")
    return bool(isinstance(parsed, dict) and parsed.get("scenarios"))


def _attempt_summary(result: dict[str, Any]) -> dict[str, Any]:
    return {
        "status": result.get("status"),
        "price_source": result.get("price_source"),
        "degraded_price": bool(result.get("degraded_price")),
        "fetched_at": result.get("fetched_at"),
        "retryable": bool(result.get("retryable")),
        "error": result.get("error"),
    }


def _with_initial_attempt(result: dict[str, Any]) -> dict[str, Any]:
    enriched = dict(result)
    enriched["retry_attempts"] = [_attempt_summary(result)]
    return enriched


def _candidate_rank(result: dict[str, Any]) -> int:
    if result.get("status") == "ok" and not result.get("degraded_price"):
        return 4
    if result.get("status") == "ok":
        return 3
    if result.get("status") == "incomplete" and _has_usable_scenarios(result):
        return 2
    return 1


def _merge_venue_candidate(previous: dict[str, Any], candidate: dict[str, Any]) -> dict[str, Any]:
    previous_rank = _candidate_rank(previous)
    candidate_rank = _candidate_rank(candidate)
    choose_candidate = candidate_rank > previous_rank or (
        candidate_rank == previous_rank
        and str(candidate.get("fetched_at") or "") >= str(previous.get("fetched_at") or "")
    )
    chosen = dict(candidate if choose_candidate else previous)
    history = list(previous.get("retry_attempts") or [_attempt_summary(previous)])
    history.append(_attempt_summary(candidate))
    chosen["retry_attempts"] = history
    return chosen


def _topic_status_and_selection(venues: dict[str, dict[str, Any]]) -> tuple[str, str | None]:
    for venue in ("kalshi", "polymarket"):
        if venues[venue].get("status") == "ok":
            return "ok", venue
    for venue in ("kalshi", "polymarket"):
        if venues[venue].get("status") == "incomplete" and _has_usable_scenarios(venues[venue]):
            return "incomplete", venue
    statuses = {str(result.get("status")) for result in venues.values()}
    if statuses == {"empty"}:
        return "empty", None
    if "search_truncated" in statuses:
        return "search_truncated", None
    return "unavailable", None


def _json_safe(value: Any) -> Any:
    if isinstance(value, Decimal):
        converted = float(value)
        if not math.isfinite(converted):
            raise ValueError("prediction-market Decimal must be finite")
        return converted
    if isinstance(value, float) and not math.isfinite(value):
        raise ValueError("prediction-market float must be finite")
    if isinstance(value, dict):
        return {str(key): _json_safe(item) for key, item in value.items()}
    if isinstance(value, (list, tuple)):
        return [_json_safe(item) for item in value]
    return value


def _parse_fetched_at(value: Any) -> datetime | None:
    try:
        parsed = datetime.fromisoformat(str(value).replace("Z", "+00:00"))
    except (TypeError, ValueError):
        return None
    return parsed.replace(tzinfo=UTC) if parsed.tzinfo is None else parsed.astimezone(UTC)


def _scenario_key(topic: str, label: Any) -> str | None:
    text = " ".join(str(label or "").lower().replace("−", "-").split())
    number = re.search(r"(\d+(?:\.\d+)?)\s*(?:bp|bps|cut|cuts)?", text)
    amount = number.group(1) if number else "0"
    if topic == "next_fomc":
        if any(token in text for token in ("unchanged", "no change", "hold", "maintain")):
            return "hold:0"
        if any(token in text for token in ("cut", "decrease", "lower")):
            return f"cut:{amount}"
        if any(token in text for token in ("hike", "increase", "raise")):
            return f"hike:{amount}"
        return None
    exact = re.search(r"(?:exactly\s+)?(\d+)\s+(?:rate\s+)?cuts?", text)
    return f"cuts:{exact.group(1)}" if exact else None


def _settlement_semantics(rule_texts: list[str]) -> dict[str, str | None]:
    text = " ".join(rule_texts).lower()
    if "target range" in text:
        rate_basis = "federal_funds_target_range"
    elif "effective federal funds rate" in text or "effr" in text:
        rate_basis = "effective_federal_funds_rate"
    else:
        rate_basis = None
    if "new york fed" in text or "federal reserve bank of new york" in text:
        publication_source = "new_york_fed"
    elif "fomc" in text and any(
        token in text for token in ("statement", "federal reserve", "board of governors")
    ):
        publication_source = "fomc_statement"
    else:
        publication_source = None
    if "nearest basis point" in text or "rounded to the nearest" in text:
        rounding = "nearest_basis_point"
    elif any(token in text for token in ("exactly", "equal to", "target range")):
        rounding = "exact_bucket_boundary"
    else:
        rounding = None
    return {
        "rate_basis": rate_basis,
        "publication_source": publication_source,
        "rounding": rounding,
    }


def _positive_number(value: Any) -> bool:
    try:
        number = float(value)
    except (TypeError, ValueError):
        return False
    return math.isfinite(number) and number > 0


def _settlement_equivalence(
    topic: str,
    kalshi_result: dict[str, Any],
    polymarket_result: dict[str, Any],
) -> dict[str, Any]:
    parsed = {
        "kalshi": kalshi_result.get("parsed_result"),
        "polymarket": polymarket_result.get("parsed_result"),
    }
    if not all(isinstance(value, dict) for value in parsed.values()):
        return {"status": "unverified", "reason": "missing_parsed_result"}
    settlements = {
        venue: value.get("settlement") if isinstance(value, dict) else None
        for venue, value in parsed.items()
    }
    if not all(isinstance(value, dict) for value in settlements.values()):
        return {"status": "unverified", "reason": "missing_settlement_contract"}
    rule_texts = {
        venue: [
            item.strip()
            for item in value.get("rule_texts", [])
            if isinstance(item, str) and item.strip()
        ]
        for venue, value in settlements.items()
    }
    if not all(rule_texts.values()):
        return {"status": "unverified", "reason": "missing_rule_text"}
    scenario_maps: dict[str, dict[str, dict[str, Any]]] = {}
    for venue, value in parsed.items():
        mapped: dict[str, dict[str, Any]] = {}
        for scenario in value.get("scenarios", []):
            if not isinstance(scenario, dict):
                continue
            key = _scenario_key(topic, scenario.get("label"))
            if key is None or key in mapped:
                return {"status": "unverified", "reason": "ambiguous_scenario_mapping"}
            mapped[key] = scenario
        scenario_maps[venue] = mapped
    if not scenario_maps["kalshi"] or set(scenario_maps["kalshi"]) != set(scenario_maps["polymarket"]):
        return {
            "status": "not_equivalent",
            "reason": "scenario_bucket_mismatch",
            "kalshi_keys": sorted(scenario_maps["kalshi"]),
            "polymarket_keys": sorted(scenario_maps["polymarket"]),
        }
    ends = {
        venue: _parse_fetched_at(value.get("scheduled_end_at"))
        for venue, value in settlements.items()
    }
    if not all(ends.values()):
        return {"status": "unverified", "reason": "missing_settlement_time"}
    end_delta = abs((ends["kalshi"] - ends["polymarket"]).total_seconds())  # type: ignore[operator]
    if end_delta > 36 * 60 * 60:
        return {"status": "not_equivalent", "reason": "settlement_time_mismatch", "delta_seconds": end_delta}
    normalized_rules = {
        venue: " ".join(rule_texts[venue]).lower() for venue in rule_texts
    }
    rule_identity_confirmed = all(
        ("fed" in text or "fomc" in text)
        and (topic != "annual_cuts" or "cut" in text)
        for text in normalized_rules.values()
    )
    if not rule_identity_confirmed:
        return {"status": "unverified", "reason": "rule_basis_not_machine_confirmed"}
    semantics = {
        venue: _settlement_semantics(rule_texts[venue]) for venue in rule_texts
    }
    semantic_keys = ("rate_basis", "publication_source", "rounding")
    for key in semantic_keys:
        values = {semantics[venue][key] for venue in semantics}
        if None in values:
            return {
                "status": "unverified",
                "reason": f"missing_{key}",
                "semantics": semantics,
            }
        if len(values) != 1:
            return {
                "status": "not_equivalent",
                "reason": f"{key}_mismatch",
                "semantics": semantics,
            }
    return {
        "status": "strict_equivalent",
        "reason": None,
        "settlement_time_delta_seconds": end_delta,
        "scenario_keys": sorted(scenario_maps["kalshi"]),
        "semantics": semantics,
    }


def _cross_venue_comparison(
    topic: str,
    venues: dict[str, dict[str, Any]],
) -> dict[str, Any]:
    kalshi_result = venues["kalshi"]
    polymarket_result = venues["polymarket"]
    settlement = _settlement_equivalence(topic, kalshi_result, polymarket_result)
    fetched = {
        "kalshi": _parse_fetched_at(kalshi_result.get("fetched_at")),
        "polymarket": _parse_fetched_at(polymarket_result.get("fetched_at")),
    }
    if not all(fetched.values()):
        return {
            "status": "disabled",
            "reason": "missing_venue_time",
            "settlement": settlement,
            "pairs": [],
        }
    delta = abs((fetched["kalshi"] - fetched["polymarket"]).total_seconds())  # type: ignore[operator]
    if delta > _MAX_PAIRED_FETCH_DELTA_SECONDS:
        return {
            "status": "disabled",
            "reason": "stale_pair",
            "paired_fetch_delta_seconds": delta,
            "settlement": settlement,
            "pairs": [],
        }
    if settlement.get("status") != "strict_equivalent":
        return {
            "status": "disabled",
            "reason": "settlement_unverified",
            "paired_fetch_delta_seconds": delta,
            "settlement": settlement,
            "pairs": [],
        }
    parsed = {
        venue: result.get("parsed_result") or {} for venue, result in venues.items()
    }
    mapped = {
        venue: {
            _scenario_key(topic, scenario.get("label")): scenario
            for scenario in value.get("scenarios", [])
            if isinstance(scenario, dict)
        }
        for venue, value in parsed.items()
    }
    for key in settlement["scenario_keys"]:
        left = mapped["kalshi"][key]
        right = mapped["polymarket"][key]
        kalshi_two_sided = (
            left.get("price_source") == "orderbook_mid"
            and not bool(left.get("one_sided"))
            and _positive_number(left.get("yes_bid_size_fp"))
            and _positive_number(left.get("yes_ask_size_fp"))
        )
        gamma_quality = right.get("gamma_quality")
        polymarket_two_sided = (
            isinstance(gamma_quality, dict)
            and gamma_quality.get("source") == "gamma_bbo_mid"
            and bool(gamma_quality.get("two_sided"))
            and _positive_number(gamma_quality.get("liquidity"))
        )
        if not kalshi_two_sided or not polymarket_two_sided:
            return {
                "status": "disabled",
                "reason": "one_sided_or_liquidity_unverified",
                "paired_fetch_delta_seconds": delta,
                "settlement": settlement,
                "pairs": [],
            }
    pairs = []
    for key in settlement["scenario_keys"]:
        left = mapped["kalshi"][key]
        right = mapped["polymarket"][key]
        kalshi_probability = float(left["probability"])
        polymarket_probability = float(right["probability"])
        pairs.append(
            {
                "scenario_key": key,
                "kalshi_probability": kalshi_probability,
                "polymarket_probability": polymarket_probability,
                "difference": kalshi_probability - polymarket_probability,
                "quality": {
                    "kalshi": {"source": left.get("price_source"), "two_sided": not bool(left.get("one_sided"))},
                    "polymarket": right.get("gamma_quality") or {"source": right.get("price_source")},
                },
            }
        )
    return {
        "status": "available",
        "reason": None,
        "comparison_quality": "gamma_derived",
        "degraded_price": True,
        "primary_venue": "kalshi",
        "secondary_venue": "polymarket",
        "paired_fetch_delta_seconds": delta,
        "settlement": settlement,
        "pairs": pairs,
    }


def _combine_topic_venues(topic: str, venues: dict[str, dict[str, Any]]) -> dict[str, Any]:
    status, selected_venue = _topic_status_and_selection(venues)
    selected = venues.get(selected_venue) if selected_venue else None
    label = _TOPICS[topic][1]
    displayed_times = [
        str(result["fetched_at"])
        for result in venues.values()
        if _has_usable_scenarios(result) and result.get("fetched_at")
    ]
    fetched_at = min(displayed_times) if displayed_times else None
    lines = [f"### {label}", f"- 상태: {status} · 선택 venue: {selected_venue or '-'}"]
    if fetched_at:
        lines.append(f"- fetched_at (표시값 중 최초): {fetched_at}")
    for venue in ("kalshi", "polymarket"):
        venue_result = venues[venue]
        lines += ["", f"#### {venue.capitalize()}"]
        if venue_result.get("fetched_at"):
            lines.append(f"- fetched_at: {venue_result['fetched_at']}")
        lines.append(str(venue_result.get("block") or "- 상태: unavailable"))
    errors = {venue: value.get("error") for venue, value in venues.items() if value.get("error")}
    comparison = _cross_venue_comparison(topic, venues)
    lines += ["", "#### Cross-venue comparison"]
    if comparison.get("status") == "available":
        lines.append(
            "- 상태: available · quality=gamma_derived · Polymarket 값은 파생 가격"
        )
        for pair in comparison.get("pairs", []):
            lines.append(
                f"- {pair['scenario_key']}: Kalshi={pair['kalshi_probability']:.4f}"
                f" · Polymarket={pair['polymarket_probability']:.4f}"
                f" · 차이={pair['difference']:+.4f}"
            )
    else:
        lines.append(
            f"- 상태: disabled · reason={comparison.get('reason') or 'not_comparable'}"
            " · 비교 숫자 미제공"
        )
    result = {
        "status": status,
        "selected_venue": selected_venue,
        "price_source": selected.get("price_source") if selected else None,
        "degraded_price": bool(selected.get("degraded_price")) if selected else False,
        "retryable": any(bool(value.get("retryable")) for value in venues.values()),
        "block": "\n".join(lines),
        "fetched_at": fetched_at,
        "scheduled_end_at": selected.get("scheduled_end_at") if selected else None,
        "venues": venues,
        "raw": {"venues": {venue: value.get("raw") for venue, value in venues.items()}},
        "parsed_result": {"venues": {venue: value.get("parsed_result") for venue, value in venues.items()}},
        "comparison": comparison,
        "error": errors or None,
    }
    return _json_safe(result)


def _fetch_topic_venues(
    topic: str,
    analysis_date: str,
    now: datetime,
    *,
    force_refresh: bool,
    refresh_venues: set[str] | None = None,
    previous_result: dict[str, Any] | None = None,
) -> dict[str, Any]:
    previous_venues = previous_result.get("venues") if isinstance(previous_result, dict) else None
    if not isinstance(previous_venues, dict):
        previous_venues = {}
    requested = (
        {"kalshi", "polymarket"}
        if refresh_venues is None
        else set(refresh_venues)
    )
    if not previous_venues:
        requested = {"kalshi", "polymarket"}
    venues: dict[str, dict[str, Any]] = {}
    for venue in ("kalshi", "polymarket"):
        prior = previous_venues.get(venue)
        if venue not in requested and isinstance(prior, dict):
            venues[venue] = prior
            continue
        if venue == "kalshi":
            candidate = kalshi.fetch_kalshi_topic(
                topic,
                analysis_date,
                now=now,
                force_refresh=force_refresh,
            )
        else:
            candidate = _polymarket_topic_result(
                topic,
                analysis_date,
                now,
                force_refresh=force_refresh,
            )
        venues[venue] = (
            _merge_venue_candidate(prior, candidate)
            if isinstance(prior, dict)
            else _with_initial_attempt(candidate)
        )
    return _combine_topic_venues(topic, venues)


def _aggregate_status(topic_results: dict[str, dict[str, Any]], guard: str | None = None) -> str:
    if guard:
        return guard
    statuses = [str(value["status"]) for value in topic_results.values()]
    if statuses and all(status == "ok" for status in statuses):
        return "ok"
    if statuses and all(status == "empty" for status in statuses):
        return "empty"
    if any(status in {"ok", "incomplete", "empty"} for status in statuses):
        return "partial"
    return "unavailable"


def _guard_topic(topic: str, guard: str) -> dict[str, Any]:
    label = _TOPICS[topic][1]
    return {
        "status": guard,
        "selected_venue": None,
        "price_source": None,
        "degraded_price": False,
        "retryable": False,
        "block": f"### {label}\n- 상태: {guard} (실시간 시장값을 소급 또는 선행 게재하지 않음)",
        "fetched_at": None,
        "venues": {},
        "raw": {"venues": {}},
        "parsed_result": {"venues": {}},
        "error": None,
    }


def prediction_markets_error_result(exc: Exception) -> SourceBlockResult:
    topics = {
        topic: {
            **_guard_topic(topic, "unavailable"),
            "block": f"### {label}\n- 상태: unavailable ({exc})",
            "error": {"kind": type(exc).__name__, "message": str(exc)},
        }
        for topic, (_query, label) in _TOPICS.items()
    }
    topics["fomc_dissent"] = {
        "status": "unavailable",
        "market_found": False,
        "price_source": None,
        "degraded_price": False,
        "retryable": False,
        "block": f"### FOMC dissent distribution\n- 상태: unavailable ({exc})",
        "fetched_at": None,
        "parsed_result": None,
        "raw": None,
        "error": {"kind": type(exc).__name__, "message": str(exc)},
    }
    return SourceBlockResult(
        block="\n\n".join(value["block"] for value in topics.values()),
        status="unavailable",
        metadata={"topics": topics},
    )


def fetch_fed_prediction_markets(
    market: str,
    analysis_date: str,
    *,
    now: datetime | None = None,
    force_refresh: bool = False,
) -> SourceBlockResult:
    current = _now(now)
    guard = _date_guard(market, analysis_date, current)
    if guard:
        topics = {topic: _guard_topic(topic, guard) for topic in _TOPICS}
        topics["fomc_dissent"] = {
            "status": guard,
            "market_found": False,
            "price_source": None,
            "degraded_price": False,
            "retryable": False,
            "block": (
                "### FOMC dissent distribution\n"
                f"- 상태: {guard} (실시간 시장값을 소급 또는 선행 게재하지 않음)"
            ),
            "fetched_at": None,
            "parsed_result": None,
            "raw": None,
            "error": None,
        }
        return SourceBlockResult(
            block="\n\n".join(value["block"] for value in topics.values()),
            status=guard,
            metadata={"analysis_date": analysis_date, "topics": topics},
        )

    topics = {
        topic: _fetch_topic_venues(
            topic,
            analysis_date,
            current,
            force_refresh=force_refresh,
        )
        for topic in _TOPICS
    }
    topics["fomc_dissent"] = fetch_fomc_dissent_analyst_topic(
        analysis_date,
        now=current,
        force_refresh=force_refresh,
    )
    fetched = sorted(value["fetched_at"] for value in topics.values() if value.get("fetched_at"))
    return SourceBlockResult(
        block="\n\n".join(value["block"] for value in topics.values()),
        status=_aggregate_status({topic: topics[topic] for topic in _TOPICS}),
        fetched_at=fetched[0] if fetched else None,
        metadata={"analysis_date": analysis_date, "topics": _json_safe(topics)},
    )


def fetch_fed_prediction_topic_snapshot(
    topic: str,
    analysis_date: str,
    *,
    now: datetime | None = None,
    force_refresh: bool = True,
    refresh_venues: set[str] | None = None,
    previous_result: dict[str, Any] | None = None,
) -> dict[str, Any]:
    """일별 snapshot용 토픽 단위 dual-venue 원본+파싱 결과."""
    if topic not in _TOPICS:
        raise ValueError(f"unsupported prediction-market topic: {topic}")
    current = _now(now)
    guard = _date_guard("us", analysis_date, current)
    if guard:
        return _guard_topic(topic, guard)
    return _fetch_topic_venues(
        topic,
        analysis_date,
        current,
        force_refresh=force_refresh,
        refresh_venues=refresh_venues,
        previous_result=previous_result,
    )
