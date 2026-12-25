"""Single Alpha Vantage HTTP transport and conservative local quota ledger.

Conclusion: every real send is recorded under a thread lock plus ``flock``
before the sender is invoked; an unrecordable request fails closed. The status
is deliberately non-authoritative because calls made outside this application
cannot be observed. A fixed midnight reset was rejected because the provider
does not publish one; ET-day and rolling-24h counts are both exposed and the
larger count drives the estimate. Rate-limit responses latch exhaustion for a
rolling 24-hour window. P4d admits only the seven non-price functions used by
fundamentals, news, insider data, and transcripts. Passing arbitrary function
names or a conflicting ``params["function"]`` was rejected because either one
would recreate the deleted Alpha price/indicator bypass.
Phase-3 mirrors each real result into the exact five-field owner credential
recorder; URL/query/body/raw-error capture remains structurally unavailable.
"""

from __future__ import annotations

import fcntl
import json
import os
import threading
from contextlib import contextmanager
from datetime import UTC, datetime, timedelta
from pathlib import Path
from typing import Any, Callable, Iterator, Mapping
from zoneinfo import ZoneInfo

import requests
from mtd_shared.market_clock import iso_utc
from mtd_shared.market_clock import utc_now as _utc_now

from tradingagents.credential_observability import record_credential_observation
from tradingagents.runtime_state import tradingagents_state_dir

ALPHA_VANTAGE_API_URL = "https://www.alphavantage.co/query"
ALPHA_VANTAGE_FREE_DAILY_LIMIT = 25
ALPHA_VANTAGE_ET = ZoneInfo("America/New_York")
_LEDGER_FILE = "alpha_vantage_calls.jsonl"
_LOCK_FILE = "alpha_vantage_calls.lock"
_PROCESS_LOCK = threading.Lock()
_RATE_LIMIT_MARKERS = (
    "rate limit",
    "requests per day",
    "call frequency",
    "higher api call frequency",
)
ALLOWED_NON_PRICE_FUNCTIONS = frozenset(
    {
        "BALANCE_SHEET",
        "CASH_FLOW",
        "EARNINGS_CALL_TRANSCRIPT",
        "INCOME_STATEMENT",
        "INSIDER_TRANSACTIONS",
        "NEWS_SENTIMENT",
        "OVERVIEW",
    }
)


def _as_utc(value: datetime) -> datetime:
    if value.tzinfo is None:
        raise ValueError("Alpha Vantage ledger timestamps must be timezone-aware")
    return value.astimezone(UTC)


def _iso_utc(value: datetime) -> str:
    return iso_utc(_as_utc(value), drop_microseconds=False)


def alpha_vantage_ledger_path() -> Path:
    return tradingagents_state_dir() / _LEDGER_FILE


@contextmanager
def _locked_ledger() -> Iterator[Path]:
    state_dir = tradingagents_state_dir()
    state_dir.mkdir(parents=True, exist_ok=True)
    lock_path = state_dir / _LOCK_FILE
    with _PROCESS_LOCK:
        with lock_path.open("a+", encoding="utf-8") as lock_file:
            fcntl.flock(lock_file.fileno(), fcntl.LOCK_EX)
            try:
                yield state_dir / _LEDGER_FILE
            finally:
                fcntl.flock(lock_file.fileno(), fcntl.LOCK_UN)


def _append_event(event: Mapping[str, Any]) -> None:
    line = json.dumps(dict(event), ensure_ascii=False, separators=(",", ":"))
    with _locked_ledger() as ledger_path:
        with ledger_path.open("a", encoding="utf-8") as ledger:
            ledger.write(line + "\n")
            ledger.flush()
            os.fsync(ledger.fileno())


def record_alpha_vantage_send(
    function_name: str,
    *,
    now: datetime | None = None,
) -> None:
    """Append one send before network I/O; never include parameters or API keys."""
    sent_at = _as_utc(now or _utc_now())
    _append_event(
        {
            "kind": "send",
            "sent_at": _iso_utc(sent_at),
            "function": str(function_name),
        }
    )


def is_alpha_vantage_rate_limit_payload(payload: object) -> bool:
    if not isinstance(payload, dict):
        return False
    notice = payload.get("Information") or payload.get("Note")
    if not isinstance(notice, str):
        return False
    normalized = notice.lower()
    return any(marker in normalized for marker in _RATE_LIMIT_MARKERS)


def record_alpha_vantage_rate_limit(*, now: datetime | None = None) -> None:
    detected_at = _as_utc(now or _utc_now())
    _append_event({"kind": "rate_limit", "detected_at": _iso_utc(detected_at)})


def _response_payload(response: requests.Response) -> object:
    try:
        return response.json()
    except (ValueError, TypeError):
        return None


def send_alpha_vantage_request(
    *,
    function_name: str,
    params: Mapping[str, Any],
    headers: Mapping[str, str] | None = None,
    timeout: float = 30,
    sender: Callable[..., requests.Response] | None = None,
    now: datetime | None = None,
) -> requests.Response:
    """Perform the only Alpha Vantage HTTP send used by TradingAgents.

    ``sender`` exists solely for deterministic tests. Production callers leave
    it unset, which resolves ``requests.get`` at call time.
    """
    normalized_function = str(function_name).strip().upper()
    if normalized_function not in ALLOWED_NON_PRICE_FUNCTIONS:
        raise ValueError(
            "Alpha Vantage function is outside the non-price boundary: "
            f"{normalized_function or '<empty>'}"
        )
    recorded_at = _as_utc(now or _utc_now())
    record_alpha_vantage_send(normalized_function, now=recorded_at)
    request_sender = sender or requests.get
    request_params = dict(params)
    request_params["function"] = normalized_function
    try:
        response = request_sender(
            ALPHA_VANTAGE_API_URL,
            params=request_params,
            headers=dict(headers) if headers else None,
            timeout=timeout,
        )
    except Exception:
        record_credential_observation(
            "alpha-vantage", "business", "transport_failure"
        )
        raise
    response_payload = _response_payload(response)
    if is_alpha_vantage_rate_limit_payload(response_payload):
        record_alpha_vantage_rate_limit(now=recorded_at)
        record_credential_observation(
            "alpha-vantage", "business", "rate_limit_failure"
        )
    elif getattr(response, "status_code", 200) >= 400:
        record_credential_observation("alpha-vantage", "business", "http_failure")
    elif isinstance(response_payload, dict) and response_payload.get("Error Message"):
        record_credential_observation(
            "alpha-vantage", "business", "provider_failure"
        )
    else:
        record_credential_observation("alpha-vantage", "business", "success")
    return response


def validate_alpha_vantage_credential() -> None:
    """Run the fixed, read-only OVERVIEW probe through the owner transport."""
    api_key = os.getenv("ALPHA_VANTAGE_API_KEY", "").strip()
    if not api_key:
        raise RuntimeError("Alpha Vantage credential is not configured")
    response = send_alpha_vantage_request(
        function_name="OVERVIEW",
        params={"symbol": "IBM", "apikey": api_key},
        timeout=20,
    )
    payload = _response_payload(response)
    if response.status_code >= 400 or not isinstance(payload, dict):
        raise RuntimeError("Alpha Vantage validation failed")
    if is_alpha_vantage_rate_limit_payload(payload) or payload.get("Error Message"):
        raise RuntimeError("Alpha Vantage validation failed")


def _parse_timestamp(value: object) -> datetime | None:
    if not isinstance(value, str) or not value.strip():
        return None
    try:
        parsed = datetime.fromisoformat(value.replace("Z", "+00:00"))
    except ValueError:
        return None
    if parsed.tzinfo is None:
        return None
    return parsed.astimezone(UTC)


def _read_events() -> list[dict[str, Any]]:
    with _locked_ledger() as ledger_path:
        if not ledger_path.exists():
            return []
        lines = ledger_path.read_text(encoding="utf-8").splitlines()
    events: list[dict[str, Any]] = []
    for line in lines:
        try:
            event = json.loads(line)
        except (json.JSONDecodeError, TypeError):
            continue
        if isinstance(event, dict):
            events.append(event)
    return events


def alpha_vantage_quota_status(*, now: datetime | None = None) -> dict[str, Any]:
    """Return the exact five-field non-authoritative public API contract."""
    current = _as_utc(now or _utc_now())
    rolling_start = current - timedelta(hours=24)
    current_et_day = current.astimezone(ALPHA_VANTAGE_ET).date()
    et_day_calls = 0
    rolling_24h_calls = 0
    rate_limit_times: list[datetime] = []

    for event in _read_events():
        if event.get("kind") == "send":
            sent_at = _parse_timestamp(event.get("sent_at"))
            if sent_at is None or sent_at > current:
                continue
            if sent_at.astimezone(ALPHA_VANTAGE_ET).date() == current_et_day:
                et_day_calls += 1
            if sent_at >= rolling_start:
                rolling_24h_calls += 1
        elif event.get("kind") == "rate_limit":
            detected_at = _parse_timestamp(event.get("detected_at"))
            if detected_at is not None and rolling_start <= detected_at <= current:
                rate_limit_times.append(detected_at)

    latest_rate_limit = max(rate_limit_times) if rate_limit_times else None
    observed_calls = max(et_day_calls, rolling_24h_calls)
    estimated_remaining = max(0, ALPHA_VANTAGE_FREE_DAILY_LIMIT - observed_calls)
    if latest_rate_limit is not None:
        estimated_remaining = 0

    return {
        "et_day_calls": et_day_calls,
        "rolling_24h_calls": rolling_24h_calls,
        "rate_limit_detected_at": (
            _iso_utc(latest_rate_limit) if latest_rate_limit is not None else None
        ),
        "estimated_remaining": estimated_remaining,
        "authoritative": False,
    }
