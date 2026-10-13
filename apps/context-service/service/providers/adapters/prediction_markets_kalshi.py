"""Kalshi Fed 예측시장 원본 어댑터.

공식 external Trade API의 series별 event를 cursor로 전부 받고, 가장 가까운 미종료
회차만 고른다. 가격 존재는 숫자 0이 아니라 주문 size로 판정하며 모든 계산은 Decimal로
수행한다. 일부 child가 깨지면 정체성과 사유를 보존해 상위 dual-venue 집계기가 분포를
완전한 것처럼 오해하지 않게 한다.
"""

from __future__ import annotations

import time
from datetime import UTC, datetime
from decimal import Decimal, InvalidOperation
from typing import Any
from zoneinfo import ZoneInfo

import requests

from service.config import get_settings

from .source_cache import source_response_cache

BASE_URL = "https://external-api.kalshi.com/trade-api/v2"
EVENTS_URL = f"{BASE_URL}/events"
ET = ZoneInfo("America/New_York")
TIMEOUT_SECONDS = 12
PAGE_LIMIT = 200
MAX_PAGES = 3
MAX_HTTP_ATTEMPTS = 3
BACKOFF_SECONDS = (0.25, 0.5)

ANALYST_TOPIC_SERIES = {
    "next_fomc": "KXFEDDECISION",
    "annual_cuts": "KXRATECUTCOUNT",
}
_OBSERVATION_TOPIC_SERIES = {
    # 7일 유동성 입장 게이트 전용이다. analyst 토픽 집합과 합치지 않는다.
    "_fomc_dissent_observation": "KXFOMCDISSENTCOUNT",
}


def _topic_series(topic: str) -> str:
    if topic in ANALYST_TOPIC_SERIES:
        return ANALYST_TOPIC_SERIES[topic]
    if topic in _OBSERVATION_TOPIC_SERIES:
        return _OBSERVATION_TOPIC_SERIES[topic]
    raise ValueError(f"unsupported Kalshi topic: {topic}")


class KalshiError(RuntimeError):
    retryable = False


class KalshiTransientError(KalshiError):
    retryable = True


def _utc_now() -> datetime:
    return datetime.now(UTC)


def _iso_utc(value: datetime) -> str:
    current = value.replace(tzinfo=UTC) if value.tzinfo is None else value.astimezone(UTC)
    return current.replace(microsecond=0).isoformat().replace("+00:00", "Z")


def _parse_time(value: Any) -> datetime | None:
    raw = str(value or "").strip()
    if not raw:
        return None
    try:
        parsed = datetime.fromisoformat(raw.replace("Z", "+00:00"))
    except ValueError:
        return None
    return parsed.replace(tzinfo=UTC) if parsed.tzinfo is None else parsed.astimezone(UTC)


def _decimal(value: Any) -> Decimal | None:
    if value in (None, ""):
        return None
    try:
        parsed = Decimal(str(value))
    except (InvalidOperation, ValueError):
        return None
    return parsed if parsed.is_finite() else None


def _probability(value: Any) -> Decimal | None:
    parsed = _decimal(value)
    return parsed if parsed is not None and Decimal(0) <= parsed <= Decimal(1) else None


def _request_events(params: dict[str, Any]) -> dict[str, Any]:
    last_error: Exception | None = None
    for attempt in range(MAX_HTTP_ATTEMPTS):
        try:
            response = requests.get(EVENTS_URL, params=params, timeout=TIMEOUT_SECONDS)
        except (requests.RequestException, TimeoutError) as exc:
            last_error = exc
        else:
            if response.status_code not in {429} and response.status_code < 500:
                response.raise_for_status()
                payload = response.json()
                if not isinstance(payload, dict):
                    raise KalshiError("Kalshi events returned a non-object payload")
                return payload
            last_error = KalshiTransientError(f"Kalshi transient HTTP {response.status_code}")
        if attempt + 1 < MAX_HTTP_ATTEMPTS:
            time.sleep(BACKOFF_SECONDS[min(attempt, len(BACKOFF_SECONDS) - 1)])
    if isinstance(last_error, KalshiTransientError):
        raise last_error
    raise KalshiTransientError(f"Kalshi request failed after {MAX_HTTP_ATTEMPTS} attempts: {last_error}")


def _fetch_pages(topic: str, *, force_refresh: bool) -> dict[str, Any]:
    series = _topic_series(topic)
    key = ("kalshi_events", series, "open", True, PAGE_LIMIT, MAX_PAGES)

    def load() -> dict[str, Any]:
        pages: list[dict[str, Any]] = []
        cursor = ""
        for _page in range(MAX_PAGES):
            params: dict[str, Any] = {
                "series_ticker": series,
                "status": "open",
                "with_nested_markets": "true",
                "limit": PAGE_LIMIT,
            }
            if cursor:
                params["cursor"] = cursor
            payload = _request_events(params)
            pages.append(payload)
            cursor = str(payload.get("cursor") or "")
            if not cursor:
                break
        return {
            "pages": pages,
            "next_cursor": cursor,
            "search_truncated": bool(cursor),
            "fetched_at": _iso_utc(_utc_now()),
        }

    return source_response_cache.get_or_load(
        key,
        load,
        ttl_seconds=get_settings().bundle_ttl_seconds,
        force_refresh=force_refresh,
    )


def _event_time(event: dict[str, Any]) -> datetime | None:
    strike = _parse_time(event.get("strike_date"))
    if strike is not None:
        return strike
    closes = [
        parsed
        for market in (event.get("markets") or [])
        if isinstance(market, dict)
        if (parsed := _parse_time(market.get("close_time"))) is not None
    ]
    return min(closes) if closes else None


def _matches_analysis_year(event: dict[str, Any], topic: str, analysis_date: str) -> bool:
    if topic != "annual_cuts":
        return True
    year = int(analysis_date[:4])
    ticker = str(event.get("event_ticker") or "").upper()
    title = str(event.get("title") or "")
    return str(year) in title or f"-{year % 100:02d}" in ticker


def _choose_event(
    pages: list[dict[str, Any]],
    topic: str,
    analysis_date: str,
    now: datetime,
) -> dict[str, Any] | None:
    candidates = [
        event
        for page in pages
        for event in (page.get("events") or [])
        if isinstance(event, dict)
        and _matches_analysis_year(event, topic, analysis_date)
        and (event_time := _event_time(event)) is not None
        and event_time > now
    ]
    return min(candidates, key=lambda event: _event_time(event) or datetime.max.replace(tzinfo=UTC)) if candidates else None


def _market_ref(market: dict[str, Any], raw_index: int) -> str:
    return str(market.get("ticker") or market.get("id") or f"raw_index:{raw_index}")


def _label(market: dict[str, Any], topic: str, raw_index: int) -> str:
    fields = (
        ("subtitle", "yes_sub_title", "title")
        if topic == "next_fomc"
        else ("yes_sub_title", "subtitle", "title")
    )
    for field in fields:
        value = str(market.get(field) or "").strip()
        if value:
            return value
    return _market_ref(market, raw_index)


def _missing(market: dict[str, Any], topic: str, raw_index: int, reason: str) -> dict[str, str]:
    return {
        "market_ref": _market_ref(market, raw_index),
        "label": _label(market, topic, raw_index),
        "reason": reason,
    }


def _parse_market(
    market: dict[str, Any],
    topic: str,
    raw_index: int,
    now: datetime,
) -> tuple[dict[str, Any] | None, dict[str, str] | None]:
    close_time = _parse_time(market.get("close_time"))
    if market.get("status") != "active" or close_time is None or close_time <= now:
        return None, _missing(market, topic, raw_index, "inactive_child")

    bid_size = _decimal(market.get("yes_bid_size_fp"))
    ask_size = _decimal(market.get("yes_ask_size_fp"))
    if bid_size is None or ask_size is None or bid_size < 0 or ask_size < 0:
        return None, _missing(market, topic, raw_index, "invalid_price")
    bid = _probability(market.get("yes_bid_dollars"))
    ask = _probability(market.get("yes_ask_dollars"))
    last = _probability(market.get("last_price_dollars"))
    has_bid = bid_size > 0
    has_ask = ask_size > 0

    scenario: dict[str, Any] = {
        "market_ref": _market_ref(market, raw_index),
        "ticker": str(market.get("ticker") or ""),
        "label": _label(market, topic, raw_index),
        "close_time": market.get("close_time"),
        "expected_expiration_time": market.get("expected_expiration_time"),
        "rules_primary": str(market.get("rules_primary") or "").strip() or None,
        "rules_secondary": str(market.get("rules_secondary") or "").strip() or None,
        "yes_bid_size_fp": bid_size,
        "yes_ask_size_fp": ask_size,
        "open_interest_fp": _decimal(market.get("open_interest_fp")),
        "volume_24h_fp": _decimal(market.get("volume_24h_fp")),
    }
    if has_bid and has_ask:
        if bid is None or ask is None:
            return None, _missing(market, topic, raw_index, "missing_price")
        if bid > ask:
            return None, _missing(market, topic, raw_index, "invalid_price")
        ratio = max(bid_size, ask_size) / min(bid_size, ask_size)
        scenario.update(
            {
                "probability": (bid + ask) / Decimal(2),
                "yes_bid_dollars": bid,
                "yes_ask_dollars": ask,
                "price_source": "orderbook_mid",
                "one_sided": False,
                "depth_skew_ratio": ratio,
                "depth_skew_side": "bid" if bid_size > ask_size else "ask",
                "depth_skew": ratio >= Decimal("10.0"),
            }
        )
        return scenario, None
    if has_bid != has_ask:
        if last is None:
            return None, _missing(market, topic, raw_index, "one_sided_without_last")
        scenario.update(
            {
                "probability": last,
                "yes_bid_dollars": bid,
                "yes_ask_dollars": ask,
                "price_source": "last_price",
                "one_sided": True,
                "depth_skew_ratio": None,
                "depth_skew_side": None,
                "depth_skew": False,
            }
        )
        return scenario, None
    return None, _missing(market, topic, raw_index, "empty_book_without_last")


def _summary_price_source(scenarios: list[dict[str, Any]]) -> str | None:
    sources = {str(scenario["price_source"]) for scenario in scenarios}
    if not sources:
        return None
    return next(iter(sources)) if len(sources) == 1 else "mixed"


def _fmt(value: Decimal | None) -> str:
    return "-" if value is None else f"{value:.4f}"


def _render(
    event: dict[str, Any],
    status: str,
    scenarios: list[dict[str, Any]],
    missing: list[dict[str, str]],
    probability_sum: Decimal | None,
    residual: Decimal | None,
    residual_state: str | None,
) -> str:
    lines = [f"- 이벤트: {event.get('title') or event.get('event_ticker')}", f"- 상태: {status}"]
    if missing:
        lines.append("- 경고: 불완전 분포 — 아래 누락을 확인하고 남은 값을 전체 분포로 해석하지 마십시오.")
        for item in missing:
            lines.append(f"- 누락: {item['label']} [{item['market_ref']}] ({item['reason']})")
    for scenario in scenarios:
        source_note = " · one-sided last_price" if scenario["price_source"] == "last_price" else ""
        lines.append(
            f"- {scenario['label']}: {_fmt(scenario['probability'])}"
            f" · source={scenario['price_source']}{source_note}"
        )
        if scenario["price_source"] == "orderbook_mid":
            lines.append(
                f"  - bid/ask={_fmt(scenario['yes_bid_dollars'])}/{_fmt(scenario['yes_ask_dollars'])}"
                f" · size={scenario['yes_bid_size_fp']}/{scenario['yes_ask_size_fp']}"
            )
            if scenario["depth_skew"]:
                lines.append(
                    f"  - depth_skew: ratio={scenario['depth_skew_ratio']:.2f}"
                    f" · larger_queue={scenario['depth_skew_side']} (정보성)"
                )
    if missing:
        lines.append("- 합계·잔차: 계산 안 함")
    else:
        lines.append(f"- 확률 합계(비정규화): {_fmt(probability_sum)}")
        lines.append(f"- 1.0 대비 잔차: {residual:+.4f}" if residual is not None else "- 1.0 대비 잔차: -")
        if residual_state:
            lines.append(f"- 호가구간 잔차 판정: {residual_state}")
    return "\n".join(lines)


def fetch_kalshi_topic(
    topic: str,
    analysis_date: str,
    *,
    now: datetime,
    force_refresh: bool = False,
) -> dict[str, Any]:
    _topic_series(topic)  # 지원 여부는 네트워크/캐시 진입 전에 검증한다.
    current = now.replace(tzinfo=UTC) if now.tzinfo is None else now.astimezone(UTC)
    try:
        fetched = _fetch_pages(topic, force_refresh=force_refresh)
    except Exception as exc:
        return {
            "venue": "kalshi",
            "status": "unavailable",
            "price_source": None,
            "degraded_price": False,
            "retryable": bool(getattr(exc, "retryable", isinstance(exc, (requests.RequestException, TimeoutError)))),
            "block": f"- 상태: unavailable ({type(exc).__name__}: {exc})",
            "fetched_at": None,
            "raw": None,
            "parsed_result": None,
            "error": {"kind": type(exc).__name__, "message": str(exc)},
        }
    pages = fetched["pages"]
    if fetched["search_truncated"]:
        return {
            "venue": "kalshi",
            "status": "search_truncated",
            "price_source": None,
            "degraded_price": False,
            "retryable": True,
            "block": "- 상태: search_truncated (cursor가 page cap 뒤에도 남음)",
            "fetched_at": fetched["fetched_at"],
            "raw": {"pages": pages, "next_cursor": fetched["next_cursor"]},
            "parsed_result": None,
            "error": None,
        }
    event = _choose_event(pages, topic, analysis_date, current)
    if event is None:
        return {
            "venue": "kalshi",
            "status": "empty",
            "price_source": None,
            "degraded_price": False,
            "retryable": False,
            "block": "- 상태: empty (가장 가까운 미종료 회차 없음)",
            "fetched_at": fetched["fetched_at"],
            "raw": {"pages": pages, "next_cursor": ""},
            "parsed_result": None,
            "error": None,
        }

    scenarios: list[dict[str, Any]] = []
    missing: list[dict[str, str]] = []
    markets = event.get("markets") if isinstance(event.get("markets"), list) else []
    if not markets:
        missing.append(
            {
                "market_ref": str(event.get("event_ticker") or "raw_event"),
                "label": str(event.get("title") or event.get("event_ticker") or "event"),
                "reason": "missing_price",
            }
        )
    for raw_index, market in enumerate(markets):
        if not isinstance(market, dict):
            missing.append(
                {"market_ref": f"raw_index:{raw_index}", "label": f"raw_index:{raw_index}", "reason": "malformed_mapping"}
            )
            continue
        scenario, missing_item = _parse_market(market, topic, raw_index, current)
        if scenario is not None:
            scenarios.append(scenario)
        if missing_item is not None:
            missing.append(missing_item)
    if not scenarios:
        return {
            "venue": "kalshi",
            "status": "unavailable",
            "price_source": None,
            "degraded_price": False,
            "retryable": True,
            "market_found": True,
            "block": "- 상태: unavailable (유효한 child scenario 없음)",
            "fetched_at": fetched["fetched_at"],
            "scheduled_end_at": event.get("strike_date"),
            "raw": {"pages": pages, "selected_event_ticker": event.get("event_ticker")},
            "parsed_result": {"event_ticker": event.get("event_ticker"), "scenarios": [], "missing_scenarios": missing},
            "error": {"kind": "ParseError", "message": "all Kalshi child markets were unusable"},
        }

    status = "incomplete" if missing else "ok"
    price_source = _summary_price_source(scenarios)
    degraded = any(scenario["price_source"] == "last_price" for scenario in scenarios)
    probability_sum = None if missing else sum((scenario["probability"] for scenario in scenarios), Decimal(0))
    residual = None if probability_sum is None else probability_sum - Decimal(1)
    can_form_interval = not missing and all(scenario["price_source"] == "orderbook_mid" for scenario in scenarios)
    residual_state = None
    bid_sum = ask_sum = None
    if can_form_interval:
        bid_sum = sum((scenario["yes_bid_dollars"] for scenario in scenarios), Decimal(0))
        ask_sum = sum((scenario["yes_ask_dollars"] for scenario in scenarios), Decimal(0))
        residual_state = "within_quote_interval" if bid_sum <= Decimal(1) <= ask_sum else "outside_quote_interval"
    elif residual is not None:
        residual_state = "deferred_missing_two_sided_interval"
    parsed = {
        "event_ticker": str(event.get("event_ticker") or ""),
        "event_title": str(event.get("title") or ""),
        "scheduled_end_at": event.get("strike_date"),
        "scenarios": scenarios,
        "missing_scenarios": missing,
        "probability_sum": probability_sum,
        "residual": residual,
        "bid_sum": bid_sum,
        "ask_sum": ask_sum,
        "residual_state": residual_state,
        "settlement": {
            "venue": "kalshi",
            "event_ref": str(event.get("event_ticker") or ""),
            "scheduled_end_at": event.get("strike_date"),
            "rule_texts": sorted(
                {
                    text
                    for scenario in scenarios
                    for text in (scenario.get("rules_primary"), scenario.get("rules_secondary"))
                    if isinstance(text, str) and text
                }
            ),
        },
    }
    return {
        "venue": "kalshi",
        "status": status,
        "price_source": price_source,
        "degraded_price": degraded,
        "retryable": status == "incomplete" or degraded,
        "market_found": True,
        "block": _render(event, status, scenarios, missing, probability_sum, residual, residual_state),
        "fetched_at": fetched["fetched_at"],
        "scheduled_end_at": event.get("strike_date"),
        "raw": {"pages": pages, "selected_event_ticker": event.get("event_ticker")},
        "parsed_result": parsed,
        "error": None,
    }
