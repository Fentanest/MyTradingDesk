"""KXFOMCDISSENTCOUNT의 ET 16:30 유동성 관측 전용 수집기.

이 모듈은 7일 입장 게이트의 원자료만 불변 저장한다. analyst 토픽·확률 블록·상태
임계는 만들지 않는다. 정해진 시각의 시장 상태를 보존해야 하므로 스케줄러 차원의 재시도와
과거 backfill은 하지 않는다. 공용 Kalshi 어댑터 안의 짧은 전송 재시도는 허용하되 실제
응답 완료 시각으로 5분 관측창 유효성을 판정한다.
"""

from __future__ import annotations

from datetime import UTC, date, datetime, timedelta
from decimal import Decimal, InvalidOperation
import logging
import os
import threading
from typing import Any, Callable
from zoneinfo import ZoneInfo

from .prediction_market_snapshot_store import (
    load_latest_snapshot,
    snapshot_exists,
    store_snapshot,
)
from .providers.adapters.prediction_markets_kalshi import fetch_kalshi_topic


logger = logging.getLogger(__name__)
ET = ZoneInfo("America/New_York")
OBSERVATION_TOPIC = "fomc_dissent_observation"
KALSHI_INTERNAL_TOPIC = "_fomc_dissent_observation"
SERIES_TICKER = "KXFOMCDISSENTCOUNT"
_TRIGGER_MINUTE_ET = 16 * 60 + 30
_OBSERVATION_WINDOW_MINUTES = 5
_MAX_VALID_LATENESS_SECONDS = _OBSERVATION_WINDOW_MINUTES * 60
_MIN_DEPTH = Decimal("5")
_MAX_ABSOLUTE_SPREAD = Decimal("0.10")
_MAX_RELATIVE_SPREAD = Decimal("0.50")
_MIN_OPEN_INTEREST = Decimal("100")
_MIN_VOLUME_24H = Decimal("10")
# 매일 ET 16:30 관측은 DST 종료일에 다음 관측까지 25시간 걸릴 수 있다.
# 스케줄러 지연 여유 1시간만 더 허용하고 26시간을 넘긴 값은 공개하지 않는다.
_MAX_PUBLIC_SNAPSHOT_AGE = timedelta(hours=26)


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
    return parsed if parsed is not None and Decimal("0") <= parsed <= Decimal("1") else None


def _selected_event(result: dict[str, Any]) -> dict[str, Any] | None:
    raw = result.get("raw")
    parsed = result.get("parsed_result")
    if not isinstance(raw, dict) or not isinstance(parsed, dict):
        return None
    selected_ticker = str(raw.get("selected_event_ticker") or parsed.get("event_ticker") or "")
    for page in raw.get("pages") or []:
        if not isinstance(page, dict):
            continue
        for event in page.get("events") or []:
            if isinstance(event, dict) and str(event.get("event_ticker") or "") == selected_ticker:
                return event
    return None


def _scenario_observation(market: dict[str, Any], now: datetime) -> dict[str, Any]:
    bid = _probability(market.get("yes_bid_dollars"))
    ask = _probability(market.get("yes_ask_dollars"))
    bid_size = _decimal(market.get("yes_bid_size_fp"))
    ask_size = _decimal(market.get("yes_ask_size_fp"))
    close_time = _parse_time(market.get("close_time"))
    active = market.get("status") == "active" and close_time is not None and close_time > now
    valid_prices = bid is not None and ask is not None and bid <= ask
    valid_depth = (
        bid_size is not None
        and ask_size is not None
        and bid_size >= 0
        and ask_size >= 0
    )
    mid = (bid + ask) / Decimal("2") if valid_prices else None
    spread_abs = ask - bid if valid_prices else None
    spread_rel = (
        spread_abs / mid
        if spread_abs is not None and mid is not None and Decimal("0") < mid < Decimal("1")
        else None
    )
    min_depth = min(bid_size, ask_size) if valid_depth else None
    open_interest = _decimal(market.get("open_interest_fp"))
    volume_24h = _decimal(market.get("volume_24h_fp"))
    two_sided = bool(active and valid_prices and valid_depth and bid_size > 0 and ask_size > 0)
    admission_reasons: list[str] = []
    if not two_sided:
        admission_reasons.append("not_two_sided")
    if min_depth is None or min_depth < _MIN_DEPTH:
        admission_reasons.append("depth_below_5")
    if not (
        (spread_abs is not None and spread_abs <= _MAX_ABSOLUTE_SPREAD)
        or (spread_rel is not None and spread_rel <= _MAX_RELATIVE_SPREAD)
    ):
        admission_reasons.append("spread_too_wide")
    if not (
        (open_interest is not None and open_interest >= _MIN_OPEN_INTEREST)
        or (volume_24h is not None and volume_24h >= _MIN_VOLUME_24H)
    ):
        admission_reasons.append("activity_below_threshold")
    return {
        "market_ticker": str(market.get("ticker") or ""),
        "label": str(market.get("yes_sub_title") or market.get("subtitle") or market.get("title") or ""),
        "status": market.get("status"),
        "close_time": market.get("close_time"),
        "active": active,
        "yes_bid_dollars": bid,
        "yes_ask_dollars": ask,
        "mid": mid,
        "spread_abs": spread_abs,
        "spread_rel": spread_rel,
        "yes_bid_size_fp": bid_size,
        "yes_ask_size_fp": ask_size,
        "min_depth": min_depth,
        "two_sided": two_sided,
        "open_interest_fp": open_interest,
        "volume_24h_fp": volume_24h,
        "admission_pass": not admission_reasons,
        "admission_reasons": admission_reasons,
    }


def _sum_present(rows: list[dict[str, Any]], key: str) -> tuple[Decimal, int]:
    values = [row.get(key) for row in rows]
    present = [value for value in values if isinstance(value, Decimal)]
    return sum(present, Decimal("0")), len(values) - len(present)


def build_observation_envelope(
    snapshot_date_et: str,
    result: dict[str, Any],
    *,
    now: datetime,
) -> dict[str, Any]:
    current = now.replace(tzinfo=UTC) if now.tzinfo is None else now.astimezone(UTC)
    observation_date = date.fromisoformat(snapshot_date_et)
    scheduled_et = datetime(
        observation_date.year,
        observation_date.month,
        observation_date.day,
        16,
        30,
        tzinfo=ET,
    )
    fetched_at = _parse_time(result.get("fetched_at"))
    observed_at = fetched_at or current
    event = _selected_event(result)
    markets = event.get("markets") if isinstance(event, dict) and isinstance(event.get("markets"), list) else []
    scenarios = [
        _scenario_observation(market, observed_at)
        for market in markets
        if isinstance(market, dict)
    ]
    active_scenarios = [row for row in scenarios if row["active"]]
    all_active_children_pass = bool(active_scenarios) and all(
        bool(row["admission_pass"]) for row in active_scenarios
    )
    oi_sum, oi_missing = _sum_present(scenarios, "open_interest_fp")
    volume_sum, volume_missing = _sum_present(scenarios, "volume_24h_fp")
    parsed = result.get("parsed_result") if isinstance(result.get("parsed_result"), dict) else {}
    status = (
        "ok"
        if event is not None and scenarios and all_active_children_pass
        else "unavailable"
    )
    lateness_seconds = (observed_at - scheduled_et.astimezone(UTC)).total_seconds()
    invalid_reasons: list[str] = []
    if status != "ok":
        invalid_reasons.append("market_unavailable")
    if not 0 <= lateness_seconds < _MAX_VALID_LATENESS_SECONDS:
        invalid_reasons.append("outside_observation_window")
    return {
        "schema_version": 1,
        "observation_kind": "fomc_dissent_liquidity_admission",
        "topic": OBSERVATION_TOPIC,
        "series_ticker": SERIES_TICKER,
        "snapshot_date_et": snapshot_date_et,
        "scheduled_for_et": scheduled_et.isoformat(),
        "observed_at": _iso_utc(observed_at),
        "fetched_at": _iso_utc(observed_at),
        "lateness_seconds": lateness_seconds,
        "valid_for_admission": not invalid_reasons,
        "invalid_reasons": invalid_reasons,
        "status": status,
        "source_status": result.get("status") or "unavailable",
        "market_found": event is not None,
        "admission": {
            "formula": (
                "every_active_child(two_sided AND min_depth>=5 AND "
                "(spread_abs<=0.10 OR spread_rel<=0.50) AND "
                "(open_interest>=100 OR volume_24h>=10))"
            ),
            "all_active_children_pass": all_active_children_pass,
            "failed_market_tickers": [
                row["market_ticker"]
                for row in active_scenarios
                if not row["admission_pass"]
            ],
        },
        "event_ticker": str(event.get("event_ticker") or "") if event else None,
        "event_title": str(event.get("title") or "") if event else None,
        "scenario_observations": scenarios,
        "aggregate": {
            "scenario_count": len(scenarios),
            "active_scenario_count": len(active_scenarios),
            "two_sided_scenario_count": sum(1 for row in scenarios if row["two_sided"]),
            "open_interest_sum_fp": oi_sum,
            "open_interest_missing_count": oi_missing,
            "volume_24h_sum_fp": volume_sum,
            "volume_24h_missing_count": volume_missing,
        },
        "source_missing_scenarios": parsed.get("missing_scenarios") or [],
        "raw": result.get("raw"),
        "error": result.get("error"),
        "stored_at": _iso_utc(_utc_now()),
    }


def _render_admitted_interval(envelope: dict[str, Any]) -> str:
    lines = [
        "### FOMC dissent distribution",
        f"- 상태: {envelope['status']}",
        f"- 이벤트: {envelope.get('event_title') or envelope.get('event_ticker') or '-'}",
        "- 값 규약: midpoint가 아닌 yes bid/ask 구간",
    ]
    for row in envelope.get("scenario_observations") or []:
        if not row.get("active"):
            continue
        lines.append(
            f"- {row.get('label') or row.get('market_ticker')}: "
            f"bid/ask={row.get('yes_bid_dollars')}/{row.get('yes_ask_dollars')} "
            f"· depth={row.get('min_depth')} · OI={row.get('open_interest_fp')} "
            f"· volume24h={row.get('volume_24h_fp')}"
        )
        if not row.get("admission_pass"):
            lines.append(
                "  - 억제 사유: " + ", ".join(row.get("admission_reasons") or [])
            )
    return "\n".join(lines)


def _structural_scenarios(envelope: dict[str, Any]) -> list[dict[str, Any]]:
    """Keep identity/reasons while suppressing every distribution number."""
    return [
        {
            "market_ticker": row.get("market_ticker"),
            "label": row.get("label"),
            "active": bool(row.get("active")),
            "admission_pass": bool(row.get("admission_pass")),
            "admission_reasons": list(row.get("admission_reasons") or []),
        }
        for row in envelope.get("scenario_observations") or []
        if isinstance(row, dict)
    ]


def _unavailable_analyst_result(
    envelope: dict[str, Any] | None,
    reasons: list[str],
) -> dict[str, Any]:
    market_found = bool(envelope and envelope.get("market_found"))
    scenarios = _structural_scenarios(envelope or {})
    event_ticker = (envelope or {}).get("event_ticker")
    event_title = (envelope or {}).get("event_title")
    lines = [
        "### FOMC dissent distribution",
        "- 상태: unavailable",
        f"- 이벤트: {event_title or event_ticker or '-'}",
        "- 분포 수치: 억제됨",
        "- 구조 사유: " + ", ".join(reasons),
    ]
    for row in scenarios:
        if row["active"] and not row["admission_pass"]:
            lines.append(
                f"- 실패 child: {row['market_ticker'] or row['label'] or '-'}"
                f" ({', '.join(row['admission_reasons']) or 'admission_failed'})"
            )
    admission = (envelope or {}).get("admission")
    return {
        "status": "unavailable",
        "market_found": market_found,
        "price_source": None,
        "degraded_price": False,
        "retryable": False,
        "block": "\n".join(lines),
        "fetched_at": (envelope or {}).get("fetched_at"),
        "parsed_result": {
            "event_ticker": event_ticker,
            "event_title": event_title,
            "scenarios": scenarios,
            "admission": {
                "formula": admission.get("formula") if isinstance(admission, dict) else None,
                "all_active_children_pass": False,
                "failed_market_tickers": (
                    admission.get("failed_market_tickers", [])
                    if isinstance(admission, dict)
                    else []
                ),
                "suppression_reasons": reasons,
            },
        },
        # Raw Kalshi rows contain the same suppressed bid/ask/liquidity numbers.
        "raw": None,
        "error": {
            "kind": "FomcDissentUnavailable",
            "reasons": reasons,
        },
    }


def fetch_fomc_dissent_analyst_topic(
    analysis_date: str,
    *,
    now: datetime,
    force_refresh: bool = False,
) -> dict[str, Any]:
    """Return the admitted live dissent event without manufacturing a midpoint.

    The seven immutable observations admitted this topic operationally.  Every
    live event must still pass the user-approved per-child formula; one failed
    active child suppresses the whole distribution while preserving
    ``market_found=true`` and structured reasons.
    """
    _ = force_refresh
    envelope = load_latest_snapshot(OBSERVATION_TOPIC, analysis_date)
    if not isinstance(envelope, dict):
        return _unavailable_analyst_result(None, ["admitted_observation_missing"])
    current = now.replace(tzinfo=UTC) if now.tzinfo is None else now.astimezone(UTC)
    observed_at = _parse_time(envelope.get("observed_at") or envelope.get("fetched_at"))
    suppression_reasons: list[str] = []
    if envelope.get("status") != "ok":
        suppression_reasons.append("active_child_admission_failed")
    if not envelope.get("valid_for_admission"):
        suppression_reasons.append("observation_not_valid_for_admission")
    if observed_at is None:
        suppression_reasons.append("snapshot_time_missing")
    elif current < observed_at or current - observed_at > _MAX_PUBLIC_SNAPSHOT_AGE:
        suppression_reasons.append("snapshot_stale")
    if suppression_reasons:
        return _unavailable_analyst_result(envelope, suppression_reasons)
    public_scenarios = [
        {key: value for key, value in row.items() if key != "mid"}
        for row in envelope["scenario_observations"]
    ]
    return {
        "status": envelope["status"],
        "market_found": envelope["market_found"],
        "price_source": "bid_ask_interval" if envelope["status"] == "ok" else None,
        "degraded_price": False,
        "retryable": False,
        "block": _render_admitted_interval(envelope),
        "fetched_at": envelope["fetched_at"],
        "parsed_result": {
            "event_ticker": envelope["event_ticker"],
            "event_title": envelope["event_title"],
            "scenarios": public_scenarios,
            "admission": envelope["admission"],
        },
        "raw": envelope.get("raw"),
        "error": envelope.get("error"),
    }


def fetch_fomc_dissent_observation(
    snapshot_date_et: str,
    *,
    now: datetime,
    force_refresh: bool = True,
) -> dict[str, Any]:
    result = fetch_kalshi_topic(
        KALSHI_INTERNAL_TOPIC,
        snapshot_date_et,
        now=now,
        force_refresh=force_refresh,
    )
    return build_observation_envelope(snapshot_date_et, result, now=now)


class FomcDissentObservationScheduler:
    def __init__(
        self,
        *,
        poll_seconds: int = 60,
        now_fn: Callable[[], datetime] | None = None,
        fetch_fn: Callable[..., dict[str, Any]] = fetch_fomc_dissent_observation,
        exists_fn: Callable[[str, str], bool] = snapshot_exists,
        store_fn: Callable[[dict[str, Any]], str] = store_snapshot,
    ) -> None:
        self._poll = max(10, poll_seconds)
        self._now_fn = now_fn or _utc_now
        self._fetch_fn = fetch_fn
        self._exists_fn = exists_fn
        self._store_fn = store_fn
        self._stop = threading.Event()
        self._thread: threading.Thread | None = None
        self._attempted_dates: set[str] = set()
        self._audited_on: set[str] = set()

    def start(self) -> None:
        if self._thread is not None:
            return
        self._thread = threading.Thread(
            target=self._loop,
            name="fomc-dissent-observation-scheduler",
            daemon=True,
        )
        self._thread.start()

    def stop(self) -> None:
        self._stop.set()

    def _loop(self) -> None:
        self._tick()
        while not self._stop.wait(self._poll):
            self._tick()

    def _tick(self) -> None:
        now = self._now_fn()
        if now.tzinfo is None:
            now = now.replace(tzinfo=UTC)
        now_et = now.astimezone(ET)
        snapshot_date = now_et.date().isoformat()
        self._audit_recent_missing(now_et)
        minutes = now_et.hour * 60 + now_et.minute
        if not (_TRIGGER_MINUTE_ET <= minutes < _TRIGGER_MINUTE_ET + _OBSERVATION_WINDOW_MINUTES):
            return
        if snapshot_date in self._attempted_dates or self._exists_fn(OBSERVATION_TOPIC, snapshot_date):
            return
        self._attempted_dates.add(snapshot_date)
        try:
            envelope = self._fetch_fn(snapshot_date, now=now, force_refresh=True)
        except Exception as exc:  # 한 시점 관측 실패도 불변 기록으로 남긴다.
            envelope = build_observation_envelope(
                snapshot_date,
                {
                    "status": "unavailable",
                    "fetched_at": _iso_utc(now),
                    "raw": None,
                    "parsed_result": None,
                    "error": {"kind": type(exc).__name__, "message": str(exc)},
                },
                now=now,
            )
        try:
            outcome = self._store_fn(envelope)
        except Exception as exc:  # 저장 장애가 다음 날 관측 스레드까지 죽이면 안 된다.
            logger.error(
                "FOMC dissent observation store failed: date_et=%s error=%s",
                snapshot_date,
                exc,
            )
            return
        logger.info(
            "FOMC dissent observation %s observed_at=%s result=%s",
            snapshot_date,
            envelope["observed_at"],
            outcome,
        )

    def _audit_recent_missing(self, now_et: datetime) -> None:
        audit_key = now_et.date().isoformat()
        if audit_key in self._audited_on:
            return
        self._audited_on.add(audit_key)
        for offset in range(1, 8):
            missing_date = (now_et.date() - timedelta(days=offset)).isoformat()
            if not self._exists_fn(OBSERVATION_TOPIC, missing_date):
                logger.warning(
                    "FOMC dissent observation missing and not backfilled: date_et=%s",
                    missing_date,
                )


_SCHEDULER: FomcDissentObservationScheduler | None = None


def start_fomc_dissent_observation_scheduler() -> None:
    global _SCHEDULER
    if _SCHEDULER is not None:
        return
    enabled = os.getenv("FOMC_DISSENT_OBSERVATION_SCHEDULER_ENABLED", "true").strip().lower()
    if enabled not in {"1", "true", "yes", "on"}:
        logger.info("FOMC dissent observation scheduler disabled")
        return
    _SCHEDULER = FomcDissentObservationScheduler()
    _SCHEDULER.start()
