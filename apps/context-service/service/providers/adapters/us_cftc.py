from __future__ import annotations

"""CFTC Traders in Financial Futures 주간 포지션 자료.

가격·호가는 LS o3105/o3106가 담당한다. 이 모듈은 CFTC가 매주 발표하는
Futures Only 자료에서 표준 E-mini NQ/ES만 골라 포지션과 주간 증감을 보완한다.
Micro E-mini는 별도 CFTC 계약이므로 이름 유사도로 대체하지 않는다.
"""

import csv
import json
import os
import threading
import time
from datetime import date, datetime, timedelta, timezone
from email.utils import parsedate_to_datetime
from io import StringIO
from pathlib import Path
from typing import Any
from zoneinfo import ZoneInfo

import pandas as pd
import requests
from pandas.tseries.holiday import USFederalHolidayCalendar
from pandas.tseries.offsets import CustomBusinessDay

from service.config import get_settings
from ._clock import KST

_CFTC_TFF_FUTURES_ONLY_URL = "https://www.cftc.gov/dea/newcot/FinFutWk.txt"
_CFTC_TFF_TIMEOUT_SECONDS = 8.0
_CFTC_CACHE_MAX_STALE_DAYS = 28
_CFTC_RELEASE_HOUR_ET = 15
_CFTC_RELEASE_MINUTE_ET = 30
_CFTC_PUBLICATION_GRACE_MINUTES = 15
_CFTC_DELAYED_RETRY_MINUTES = 30
_CFTC_DELAYED_MAX_ATTEMPTS = 12
_CFTC_SOURCE_FAILURE_MAX_ATTEMPTS = 3
_CFTC_SOURCE_FAILURE_BACKOFF_SECONDS = 60
_CFTC_SOURCE_FAILURE_BACKOFF_MAX_SECONDS = 15 * 60
_CFTC_HEADERS = {
    "User-Agent": "mytradingdesk-context-service/0.1",
    "Accept": "text/plain,text/csv,*/*",
}
_CFTC_CONTRACTS = {
    "NQ": {
        "contract_market_code": "209742",
        "market_name": "NASDAQ MINI - CHICAGO MERCANTILE EXCHANGE",
    },
    "ES": {
        "contract_market_code": "13874A",
        "market_name": "E-MINI S&P 500 - CHICAGO MERCANTILE EXCHANGE",
    },
}
_CFTC_CACHE_LOCK = threading.Lock()


def _cache_path() -> Path:
    cache_dir = Path(get_settings().data_root) / "raw" / "cftc"
    cache_dir.mkdir(parents=True, exist_ok=True)
    return cache_dir / "tff-futures-only-current.json"


def _audit_path() -> Path:
    audit_dir = Path(get_settings().data_root) / "diagnostics"
    audit_dir.mkdir(parents=True, exist_ok=True)
    return audit_dir / "cftc-outbound-audit.jsonl"


def _refresh_state_path() -> Path:
    audit_dir = Path(get_settings().data_root) / "diagnostics"
    audit_dir.mkdir(parents=True, exist_ok=True)
    return audit_dir / "cftc-refresh-state.json"


def _record_cftc_outbound(
    *,
    outcome: str,
    origin: str,
    result: str,
    observed_at: datetime,
    status_code: int | None = None,
    release_id: str = "",
    expected_as_of: str = "",
    received_as_of: str = "",
    publication_status: str = "",
) -> None:
    """외부 접촉 여부를 CFTC 전용 append-only 원장에 남긴다.

    ``sent``는 HTTP 응답 성공 여부가 아니라 소켓 전송을 시도했다는 뜻이다.
    ``skipped``는 admission gate가 전송 전에 닫았다는 뜻이라 냉각 기산점이 아니다.
    """

    row = {
        "schema_version": 1,
        "source": "cftc_tff_futures_only",
        "target": _CFTC_TFF_FUTURES_ONLY_URL,
        "outcome": outcome,
        "origin": str(origin or "unspecified"),
        "result": result,
        "actual_external_contact": outcome == "sent",
        "observed_at_utc": observed_at.astimezone(timezone.utc).isoformat(),
        "observed_at_kst": observed_at.astimezone(KST).isoformat(),
    }
    if status_code is not None:
        row["status_code"] = status_code
    for key, value in (
        ("release_id", release_id),
        ("expected_as_of", expected_as_of),
        ("received_as_of", received_as_of),
        ("publication_status", publication_status),
    ):
        if value:
            row[key] = value
    path = _audit_path()
    with path.open("a", encoding="utf-8") as handle:
        handle.write(json.dumps(row, ensure_ascii=True, separators=(",", ":")) + "\n")
        handle.flush()
        os.fsync(handle.fileno())


def _write_json_atomic(path: Path, payload: dict[str, Any]) -> None:
    temporary = path.with_name(f".{path.name}.{os.getpid()}.{time.time_ns()}.tmp")
    try:
        with temporary.open("x", encoding="utf-8") as handle:
            json.dump(payload, handle, ensure_ascii=True, separators=(",", ":"))
            handle.flush()
            os.fsync(handle.fileno())
        os.replace(temporary, path)
        directory_fd = os.open(path.parent, os.O_RDONLY)
        try:
            os.fsync(directory_fd)
        finally:
            os.close(directory_fd)
    finally:
        temporary.unlink(missing_ok=True)


class CFTCPublicationGate(RuntimeError):
    def __init__(self, status: str, state: dict[str, Any]):
        super().__init__(status)
        self.status = status
        self.state = state


class CFTCSourceError(RuntimeError):
    def __init__(
        self,
        status: str,
        *,
        status_code: int | None = None,
        retry_after_seconds: int | None = None,
    ):
        super().__init__(status)
        self.status = status
        self.status_code = status_code
        self.retry_after_seconds = retry_after_seconds


def _parse_int(value: Any) -> int | None:
    text = str(value or "").replace(",", "").strip()
    if not text or text == ".":
        return None
    try:
        return int(float(text))
    except (TypeError, ValueError, OverflowError):
        return None


def _parse_date(value: Any) -> str:
    text = str(value or "").strip()
    for pattern in ("%m/%d/%Y", "%Y-%m-%d", "%y%m%d"):
        try:
            return (
                datetime.strptime(text, pattern)
                .replace(tzinfo=timezone.utc)
                .date()
                .isoformat()
            )
        except ValueError:
            continue
    return ""


def _normalize_row(row: list[str]) -> dict[str, Any] | None:
    # CFTC TFF Futures Only comma-delimited field order. The indices are pinned to
    # the official variable-name contract rather than inferred from market names.
    if len(row) < 41:
        return None
    contract_code = row[3].strip()
    product = next(
        (
            key
            for key, contract in _CFTC_CONTRACTS.items()
            if contract["contract_market_code"] == contract_code
        ),
        "",
    )
    if not product:
        return None
    expected_name = _CFTC_CONTRACTS[product]["market_name"]
    market_name = row[0].strip()
    if market_name != expected_name:
        return None

    return {
        "product_code": product,
        "market_name": market_name,
        "contract_market_code": contract_code,
        "as_of_date": _parse_date(row[2]) or _parse_date(row[1]),
        "open_interest_all": _parse_int(row[7]),
        "dealer_long": _parse_int(row[8]),
        "dealer_short": _parse_int(row[9]),
        "asset_manager_long": _parse_int(row[11]),
        "asset_manager_short": _parse_int(row[12]),
        "leveraged_funds_long": _parse_int(row[14]),
        "leveraged_funds_short": _parse_int(row[15]),
        "other_reportables_long": _parse_int(row[17]),
        "other_reportables_short": _parse_int(row[18]),
        "total_reportable_long": _parse_int(row[20]),
        "total_reportable_short": _parse_int(row[21]),
        "nonreportable_long": _parse_int(row[22]),
        "nonreportable_short": _parse_int(row[23]),
        "change_open_interest": _parse_int(row[24]),
        "change_dealer_long": _parse_int(row[25]),
        "change_dealer_short": _parse_int(row[26]),
        "change_asset_manager_long": _parse_int(row[28]),
        "change_asset_manager_short": _parse_int(row[29]),
        "change_leveraged_funds_long": _parse_int(row[31]),
        "change_leveraged_funds_short": _parse_int(row[32]),
    }


def parse_tff_futures_only(text: str) -> dict[str, dict[str, Any]]:
    selected: dict[str, dict[str, Any]] = {}
    for row in csv.reader(StringIO(text)):
        normalized = _normalize_row(row)
        if normalized:
            selected[normalized["product_code"]] = normalized
    return selected


def _most_recent_expected_as_of(now_et: datetime) -> datetime.date:
    release = now_et.replace(
        hour=_CFTC_RELEASE_HOUR_ET,
        minute=_CFTC_RELEASE_MINUTE_ET,
        second=0,
        microsecond=0,
    )
    days_since_friday = (now_et.weekday() - 4) % 7
    latest_release = release - timedelta(days=days_since_friday)
    if latest_release > now_et:
        latest_release -= timedelta(days=7)
    return (latest_release - timedelta(days=3)).date()


def _release_context(now_utc: datetime) -> dict[str, str]:
    now_et = now_utc.astimezone(ZoneInfo("America/New_York"))
    expected = _most_recent_expected_as_of(now_et)
    release_at_et = datetime.combine(
        expected + timedelta(days=3),
        datetime.min.time(),
        tzinfo=ZoneInfo("America/New_York"),
    ).replace(hour=_CFTC_RELEASE_HOUR_ET, minute=_CFTC_RELEASE_MINUTE_ET)
    release_at_utc = release_at_et.astimezone(timezone.utc)
    return {
        "release_id": f"tff-futures-only:{expected.isoformat()}",
        "expected_as_of": expected.isoformat(),
        "expected_release_at_utc": release_at_utc.isoformat(),
        "refresh_eligible_at_utc": (
            release_at_utc + timedelta(minutes=_CFTC_PUBLICATION_GRACE_MINUTES)
        ).isoformat(),
    }


def _received_as_of(rows: dict[str, dict[str, Any]]) -> str:
    dates = sorted(
        {
            str(row.get("as_of_date") or "")
            for row in rows.values()
            if str(row.get("as_of_date") or "")
        }
    )
    return dates[0] if len(dates) == 1 else ""


def _publication_metadata(
    rows: dict[str, dict[str, Any]], now_utc: datetime
) -> dict[str, str]:
    context = _release_context(now_utc)
    received = _received_as_of(rows)
    status = (
        "ok"
        if received and received >= context["expected_as_of"]
        else "publication_delayed"
    )
    return {
        **context,
        "received_as_of": received,
        "publication_status": status,
    }


def _read_refresh_state() -> dict[str, Any] | None:
    path = _refresh_state_path()
    try:
        payload = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, TypeError, ValueError):
        return None
    return payload if isinstance(payload, dict) else None


def _fresh_release_state(context: dict[str, str]) -> dict[str, Any]:
    return {
        "schema_version": 1,
        **context,
        "status": "eligible",
        "delayed_attempts": 0,
        "first_sent_at_utc": "",
        "last_sent_at_utc": "",
        "next_eligible_at_utc": context["refresh_eligible_at_utc"],
        "received_as_of": "",
        "source_failure_attempts": 0,
        "last_failure": "",
    }


def _current_refresh_state(now_utc: datetime) -> dict[str, Any]:
    context = _release_context(now_utc)
    state = _read_refresh_state()
    if not state or state.get("release_id") != context["release_id"]:
        return _fresh_release_state(context)
    return state


def _admit_delayed_refresh(
    now_utc: datetime, *, reset_source_gate: bool = False
) -> dict[str, Any]:
    state = _current_refresh_state(now_utc)
    source_status = str(state.get("status") or "")
    if source_status.startswith("source_"):
        if reset_source_gate:
            state.update(
                {
                    "status": "eligible",
                    "source_failure_attempts": 0,
                    "last_failure": "",
                    "next_eligible_at_utc": now_utc.isoformat(),
                }
            )
            _write_json_atomic(_refresh_state_path(), state)
        elif source_status in {"source_blocked", "source_error_exhausted"}:
            raise CFTCPublicationGate(source_status, state)
        else:
            try:
                source_next_eligible = datetime.fromisoformat(
                    str(state.get("next_eligible_at_utc") or "")
                ).astimezone(timezone.utc)
            except ValueError:
                source_next_eligible = now_utc
            if now_utc < source_next_eligible:
                raise CFTCPublicationGate(f"{source_status}_backoff", state)
    if state.get("status") == "ok":
        raise CFTCPublicationGate("release_already_current", state)
    attempts = int(state.get("delayed_attempts") or 0)
    if attempts >= _CFTC_DELAYED_MAX_ATTEMPTS:
        state["status"] = "publication_delayed_exhausted"
        _write_json_atomic(_refresh_state_path(), state)
        raise CFTCPublicationGate("publication_delayed_exhausted", state)
    try:
        next_eligible = datetime.fromisoformat(
            str(state.get("next_eligible_at_utc") or "")
        ).astimezone(timezone.utc)
    except ValueError:
        next_eligible = now_utc
    if now_utc < next_eligible:
        raise CFTCPublicationGate("publication_delayed_backoff", state)
    return state


def _retry_after_seconds(response: requests.Response, now_utc: datetime) -> int | None:
    value = str(response.headers.get("Retry-After") or "").strip()
    if not value:
        return None
    try:
        return max(0, int(value))
    except ValueError:
        pass
    try:
        retry_at = parsedate_to_datetime(value)
        if retry_at.tzinfo is None:
            retry_at = retry_at.replace(tzinfo=timezone.utc)
        return max(
            0, int((retry_at.astimezone(timezone.utc) - now_utc).total_seconds())
        )
    except (TypeError, ValueError, OverflowError):
        return None


def _record_source_failure(
    error: CFTCSourceError, now_utc: datetime, prior_state: dict[str, Any]
) -> dict[str, Any]:
    state = {**prior_state}
    attempts = int(state.get("source_failure_attempts") or 0) + 1
    status = error.status
    next_eligible = ""
    if status == "source_blocked":
        # 403 has no invented fixed cooldown. A new release resets this state; an
        # operator may explicitly reset it after correcting the external cause.
        next_eligible = ""
    elif status == "source_throttled":
        delay = error.retry_after_seconds
        if delay is None:
            delay = _CFTC_DELAYED_RETRY_MINUTES * 60
        next_eligible = (now_utc + timedelta(seconds=delay)).isoformat()
    else:
        delay = min(
            _CFTC_SOURCE_FAILURE_BACKOFF_SECONDS * (2 ** max(0, attempts - 1)),
            _CFTC_SOURCE_FAILURE_BACKOFF_MAX_SECONDS,
        )
        next_eligible = (now_utc + timedelta(seconds=delay)).isoformat()
        if attempts >= _CFTC_SOURCE_FAILURE_MAX_ATTEMPTS:
            status = "source_error_exhausted"
            next_eligible = ""
    state.update(
        {
            "schema_version": 1,
            "status": status,
            "source_failure_attempts": attempts,
            "last_failure": error.status,
            "last_failure_status_code": error.status_code,
            "last_sent_at_utc": now_utc.isoformat(),
            "next_eligible_at_utc": next_eligible,
        }
    )
    if not state.get("first_sent_at_utc"):
        state["first_sent_at_utc"] = now_utc.isoformat()
    _write_json_atomic(_refresh_state_path(), state)
    return state


def _record_publication_result(
    payload: dict[str, Any], now_utc: datetime, prior_state: dict[str, Any]
) -> dict[str, Any]:
    status = str(payload.get("publication_status") or "publication_delayed")
    state = {**prior_state}
    state.update(
        {
            "schema_version": 1,
            "release_id": payload["release_id"],
            "expected_as_of": payload["expected_as_of"],
            "expected_release_at_utc": payload["expected_release_at_utc"],
            "refresh_eligible_at_utc": payload["refresh_eligible_at_utc"],
            "status": status,
            "last_sent_at_utc": now_utc.isoformat(),
            "received_as_of": payload.get("received_as_of") or "",
        }
    )
    if not state.get("first_sent_at_utc"):
        state["first_sent_at_utc"] = now_utc.isoformat()
    if status == "publication_delayed":
        state["delayed_attempts"] = int(state.get("delayed_attempts") or 0) + 1
        state["next_eligible_at_utc"] = (
            now_utc + timedelta(minutes=_CFTC_DELAYED_RETRY_MINUTES)
        ).isoformat()
        if state["delayed_attempts"] >= _CFTC_DELAYED_MAX_ATTEMPTS:
            state["status"] = "publication_delayed_exhausted"
    else:
        state["next_eligible_at_utc"] = ""
    state["source_failure_attempts"] = 0
    state["last_failure"] = ""
    state.pop("last_failure_status_code", None)
    _write_json_atomic(_refresh_state_path(), state)
    return state


def _next_release_expiry(now_et: datetime) -> datetime:
    days_until_friday = (4 - now_et.weekday()) % 7
    release = (now_et + timedelta(days=days_until_friday)).replace(
        hour=_CFTC_RELEASE_HOUR_ET,
        minute=_CFTC_RELEASE_MINUTE_ET,
        second=0,
        microsecond=0,
    )
    expiry = release + timedelta(minutes=_CFTC_PUBLICATION_GRACE_MINUTES)
    if expiry <= now_et:
        expiry += timedelta(days=7)
    return expiry


def _cache_expiry(rows: dict[str, dict[str, Any]], now_utc: datetime) -> datetime:
    now_et = now_utc.astimezone(ZoneInfo("America/New_York"))
    expected_as_of = _most_recent_expected_as_of(now_et)
    row_dates = {
        date.fromisoformat(str(row.get("as_of_date")))
        for row in rows.values()
        if row.get("as_of_date")
    }
    if row_dates and min(row_dates) >= expected_as_of:
        return _next_release_expiry(now_et).astimezone(timezone.utc)
    return now_utc + timedelta(minutes=_CFTC_DELAYED_RETRY_MINUTES)


def _read_cache(path: Path) -> dict[str, Any] | None:
    try:
        payload = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError, TypeError):
        return None
    if not isinstance(payload, dict) or not isinstance(payload.get("rows"), dict):
        return None
    try:
        datetime.fromisoformat(str(payload["fetched_at_utc"]))
        datetime.fromisoformat(str(payload["expires_at_utc"]))
    except (KeyError, TypeError, ValueError):
        return None
    return payload


def _cache_is_fresh(payload: dict[str, Any], now_utc: datetime) -> bool:
    try:
        expiry = datetime.fromisoformat(str(payload["expires_at_utc"]))
    except (KeyError, TypeError, ValueError):
        return False
    return expiry.astimezone(timezone.utc) > now_utc


def _cache_is_usable_stale(payload: dict[str, Any], now_utc: datetime) -> bool:
    try:
        fetched = datetime.fromisoformat(str(payload["fetched_at_utc"])).astimezone(
            timezone.utc
        )
    except (KeyError, TypeError, ValueError):
        return False
    return now_utc - fetched <= timedelta(days=_CFTC_CACHE_MAX_STALE_DAYS)


def _fetch_current(now_utc: datetime, *, origin: str) -> dict[str, Any]:
    context = _release_context(now_utc)
    try:
        response = requests.get(
            _CFTC_TFF_FUTURES_ONLY_URL,
            headers=_CFTC_HEADERS,
            timeout=_CFTC_TFF_TIMEOUT_SECONDS,
        )
    except requests.RequestException as exc:
        _record_cftc_outbound(
            outcome="sent",
            origin=origin,
            result=f"transport_error:{type(exc).__name__}",
            observed_at=now_utc,
            release_id=context["release_id"],
            expected_as_of=context["expected_as_of"],
            publication_status="source_transport_error",
        )
        raise CFTCSourceError("source_transport_error") from exc
    if not response.ok:
        if response.status_code == 403:
            source_status = "source_blocked"
        elif response.status_code == 429:
            source_status = "source_throttled"
        elif 500 <= response.status_code <= 599:
            source_status = "source_error"
        else:
            source_status = "source_rejected"
        _record_cftc_outbound(
            outcome="sent",
            origin=origin,
            result="http_error",
            observed_at=now_utc,
            status_code=response.status_code,
            release_id=context["release_id"],
            expected_as_of=context["expected_as_of"],
            publication_status=source_status,
        )
        raise CFTCSourceError(
            source_status,
            status_code=response.status_code,
            retry_after_seconds=_retry_after_seconds(response, now_utc),
        )
    rows = parse_tff_futures_only(response.text)
    if set(rows) != set(_CFTC_CONTRACTS):
        _record_cftc_outbound(
            outcome="sent",
            origin=origin,
            result="payload_incomplete",
            observed_at=now_utc,
            status_code=response.status_code,
            release_id=context["release_id"],
            expected_as_of=context["expected_as_of"],
            publication_status="source_payload_invalid",
        )
        raise CFTCSourceError(
            "source_payload_invalid", status_code=response.status_code
        )
    publication = _publication_metadata(rows, now_utc)
    expiry = _cache_expiry(rows, now_utc)
    payload = {
        "source_url": _CFTC_TFF_FUTURES_ONLY_URL,
        "fetched_at_utc": now_utc.isoformat(),
        "expires_at_utc": expiry.isoformat(),
        **publication,
        "rows": rows,
    }
    _record_cftc_outbound(
        outcome="sent",
        origin=origin,
        result="http_ok",
        observed_at=now_utc,
        status_code=response.status_code,
        release_id=publication["release_id"],
        expected_as_of=publication["expected_as_of"],
        received_as_of=publication["received_as_of"],
        publication_status=publication["publication_status"],
    )
    return payload


def _net_metrics(row: dict[str, Any], prefix: str) -> dict[str, Any]:
    long_value = row.get(f"{prefix}_long")
    short_value = row.get(f"{prefix}_short")
    open_interest = row.get("open_interest_all")
    if not isinstance(long_value, int) or not isinstance(short_value, int):
        return {
            "net_contracts": None,
            "net_share_of_gross": None,
            "net_share_of_open_interest": None,
        }
    net = long_value - short_value
    gross = long_value + short_value
    return {
        "net_contracts": net,
        "net_share_of_gross": (net / gross) if gross else None,
        "net_share_of_open_interest": (
            net / open_interest
            if isinstance(open_interest, int) and open_interest != 0
            else None
        ),
    }


def _federal_business_sessions_since(as_of: str, now_utc: datetime) -> int | None:
    try:
        start = date.fromisoformat(as_of) + timedelta(days=1)
    except (TypeError, ValueError):
        return None
    end = now_utc.astimezone(ZoneInfo("America/New_York")).date()
    if end < start:
        return 0
    sessions = pd.date_range(
        start=start,
        end=end,
        freq=CustomBusinessDay(calendar=USFederalHolidayCalendar()),
    )
    return len(sessions)


def get_cftc_weekly_positioning(
    product_code: str,
    *,
    now_utc: datetime | None = None,
    allow_refresh: bool = False,
    refresh_origin: str = "cache_consumer",
    reset_source_gate: bool = False,
) -> dict[str, Any] | None:
    """주간 포지션을 cache-only로 읽는다.

    일반 bundle/panel 소비자는 기본값을 사용하므로 만료·결손만으로 CFTC에 접촉하지
    않는다. 운영자가 별도 격리 probe/refresh에서 ``allow_refresh=True``를 명시한
    경우에만 한 번의 HTTP 전송이 admission을 통과한다.
    """

    product = str(product_code or "").strip().upper()
    if product not in _CFTC_CONTRACTS:
        return None
    observed_at = (now_utc or datetime.now(timezone.utc)).astimezone(timezone.utc)
    path = _cache_path()

    with _CFTC_CACHE_LOCK:
        cached = _read_cache(path) if path.exists() else None
        payload = cached
        status = "fresh"
        if not cached or not _cache_is_fresh(cached, observed_at):
            if not allow_refresh:
                _record_cftc_outbound(
                    outcome="skipped",
                    origin=refresh_origin,
                    result="refresh_not_admitted",
                    observed_at=observed_at,
                )
                if not cached or not _cache_is_usable_stale(cached, observed_at):
                    return None
                payload = cached
                status = "stale"
            else:
                try:
                    prior_state = _admit_delayed_refresh(
                        observed_at, reset_source_gate=reset_source_gate
                    )
                    payload = _fetch_current(observed_at, origin=refresh_origin)
                    derived_publication = _publication_metadata(
                        payload.get("rows") or {}, observed_at
                    )
                    for key, value in derived_publication.items():
                        payload.setdefault(key, value)
                    refresh_state = _record_publication_result(
                        payload, observed_at, prior_state
                    )
                    payload["publication_status"] = refresh_state["status"]
                    _write_json_atomic(path, payload)
                    status = (
                        "fresh"
                        if refresh_state["status"] == "ok"
                        else refresh_state["status"]
                    )
                except CFTCPublicationGate as exc:
                    context = _release_context(observed_at)
                    _record_cftc_outbound(
                        outcome="skipped",
                        origin=refresh_origin,
                        result=exc.status,
                        observed_at=observed_at,
                        release_id=context["release_id"],
                        expected_as_of=context["expected_as_of"],
                        publication_status=exc.status,
                    )
                    payload = cached
                    status = exc.status
                except CFTCSourceError as exc:
                    source_state = _record_source_failure(exc, observed_at, prior_state)
                    payload = cached
                    status = str(source_state["status"])
                except (requests.RequestException, OSError, ValueError):
                    if not cached or not _cache_is_usable_stale(cached, observed_at):
                        return None
                    payload = cached
                    status = "stale"
        elif str(cached.get("publication_status") or "ok") != "ok":
            status = str(cached.get("publication_status"))

        row = (payload.get("rows") or {}).get(product) if payload else None
        if not isinstance(row, dict):
            return None
        publication = {
            **_publication_metadata(payload.get("rows") or {}, observed_at),
            **{
                key: payload.get(key)
                for key in (
                    "release_id",
                    "expected_as_of",
                    "received_as_of",
                    "expected_release_at_utc",
                    "refresh_eligible_at_utc",
                    "publication_status",
                )
                if payload.get(key) is not None
            },
        }
        if status.startswith(("publication_delayed", "source_")):
            publication["publication_status"] = status
        cache_status = (
            "stale_fallback"
            if status
            in {
                "publication_delayed_exhausted",
                "source_blocked",
                "source_error_exhausted",
                "source_error",
                "source_rejected",
                "source_payload_invalid",
                "source_throttled",
                "source_throttled_backoff",
                "source_transport_error",
                "source_transport_error_backoff",
            }
            else status
        )
        return {
            **row,
            "source": "CFTC Traders in Financial Futures, Futures Only",
            "cadence": "weekly",
            "release_schedule": "Friday 15:30 America/New_York (generally; Tuesday positions)",
            "cache_status": cache_status,
            "cache_fetched_at_utc": payload.get("fetched_at_utc"),
            "cache_expires_at_utc": payload.get("expires_at_utc"),
            **publication,
            "market_sessions_since_as_of": _federal_business_sessions_since(
                str(row.get("as_of_date") or ""), observed_at
            ),
            "market_session_calendar": "USFederalHolidayCalendar",
            "position_metrics": {
                "asset_manager": _net_metrics(row, "asset_manager"),
                "leveraged_funds": _net_metrics(row, "leveraged_funds"),
            },
        }
