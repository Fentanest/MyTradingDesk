"""SEC transport, recovery, and client-identity observation boundary.

Phase-3 records only the logical SEC client identity and safe outcome class at
the actual send. URLs, response bodies, raw errors, and User-Agent values are
excluded from the common recorder.
"""

from __future__ import annotations

import fcntl
import hashlib
import html
import json
import logging
import math
import os
import re
import time
from contextlib import contextmanager
from contextvars import ContextVar
from datetime import UTC, datetime
from email.utils import parsedate_to_datetime
from pathlib import Path
from threading import Lock
from typing import Any, Dict, Iterable, Iterator, List, Optional
from urllib.parse import urlsplit

import requests
from bs4 import BeautifulSoup

from service.config import get_settings
from service.source_maintenance import SourceMaintenanceBlocked, source_maintenance

from ...credential_observability import record_credential_observation
from ._clock import KST

logger = logging.getLogger(__name__)

_SEC_COMPANY_TICKERS_URL = "https://www.sec.gov/files/company_tickers_exchange.json"
_SEC_SUBMISSIONS_URL = "https://data.sec.gov/submissions/CIK{cik}.json"
_SEC_COMPANYFACTS_URL = "https://data.sec.gov/api/xbrl/companyfacts/CIK{cik}.json"
_SEC_ARCHIVES_BASE = "https://www.sec.gov/Archives/edgar/data"
_SEC_CACHE_REFRESH_DAYS = 1
_SEC_USER_AGENT_ENV = "SEC_API_USER_AGENT"
_SEC_TICKER_MAP_MIN_ENTRIES = 5_000
_SEC_REQUEST_MIN_INTERVAL_SECONDS = 1.1
_SEC_RATE_BACKOFF_SECONDS = 24 * 60 * 60.0
_SEC_TRANSIENT_BACKOFF_BASE_SECONDS = 5.0
_SEC_TRANSIENT_BACKOFF_MAX_SECONDS = 5 * 60.0
_SEC_REQUEST_TIMEOUT_SECONDS = 25.0
_SEC_COMPANYFACTS_CACHE_TTL_SECONDS = 7 * 24 * 60 * 60
_SEC_SUBMISSIONS_CACHE_TTL_SECONDS = 24 * 60 * 60
_SEC_AUDIT_MAX_BYTES = 2 * 1024 * 1024
_SEC_AUDIT_ROTATIONS = 5
_SEC_RECOVERY_FILE_GID_ENV = "SEC_RECOVERY_FILE_GID"
# Shared SEC diagnostics group: matches WTS Compose and BT core-engine APP_GID defaults.
_SEC_DEFAULT_RECOVERY_FILE_GID = 1000
_SEC_LOCK_FILE_MODE = 0o660
_SEC_DIAGNOSTIC_OVERRIDE_ANCHOR_ENV = "SEC_RECOVERY_DIAGNOSTIC_ANCHOR"
_SEC_DIAGNOSTIC_BODY_EXCERPT_LIMIT = 4_096
_SEC_DIAGNOSTIC_RESPONSE_HEADERS = {
    "age",
    "cache-control",
    "content-length",
    "content-type",
    "date",
    "retry-after",
    "server",
    "via",
    "x-amz-cf-id",
    "x-amz-cf-pop",
    "x-cache",
    "x-cache-key",
    "x-request-id",
}

_SEC_HTTP_LOCK = Lock()
_SEC_TICKER_MAP_LOCK = Lock()
_SEC_COMPANYFACTS_LOCK = Lock()
_SEC_AUDIT_LOCK = Lock()
_SEC_RECOVERY_COOLDOWN_OVERRIDE: ContextVar[bool] = ContextVar(
    "sec_recovery_cooldown_override",
    default=False,
)

_US_EXCHANGE_SUFFIXES = (".NS", ".BO", ".T", ".HK", ".L", ".TO", ".AX", ".KS", ".KQ")
_FILING_PRIORITY_KEYWORDS = (
    "revenue",
    "margin",
    "guidance",
    "demand",
    "inventory",
    "lease",
    "debt",
    "liquidity",
    "cash flow",
    "impairment",
    "restructuring",
    "contingenc",
    "litigation",
    "tax",
    "goodwill",
    "segment",
    "concentration",
    "related party",
    "share-based",
    "stock-based",
    "credit",
    "covenant",
    "capital expenditure",
    "backlog",
    "supply",
)

_SEC_STATEMENT_LINE_ITEMS = {
    "Income statement": [
        ("Revenue", ("RevenueFromContractWithCustomerExcludingAssessedTax", "RevenueFromContractWithCustomerIncludingAssessedTax", "SalesRevenueNet", "Revenues")),
        ("Cost of revenue", ("CostOfGoodsSold", "CostOfSales", "CostOfRevenue", "CostOfGoodsAndServicesSold")),
        ("Gross profit", ("GrossProfit",)),
        ("Research and development", ("ResearchAndDevelopmentExpense",)),
        ("Selling, general and administrative", ("SellingGeneralAndAdministrativeExpense",)),
        ("Operating expenses", ("OperatingExpenses",)),
        ("Operating income", ("OperatingIncomeLoss",)),
        ("Pre-tax income", ("IncomeBeforeTaxExpenseBenefit", "PretaxIncomeLoss")),
        ("Net income", ("NetIncomeLoss", "ProfitLoss")),
        ("Diluted EPS", ("EarningsPerShareDiluted",)),
    ],
    "Balance sheet": [
        ("Cash and equivalents", ("CashAndCashEquivalentsAtCarryingValue",)),
        ("Short-term investments", ("ShortTermInvestments", "AvailableForSaleSecuritiesCurrent", "MarketableSecuritiesCurrent")),
        ("Accounts receivable", ("AccountsReceivableNetCurrent",)),
        ("Inventory", ("InventoryNet",)),
        ("Current assets", ("AssetsCurrent",)),
        ("Property, plant and equipment", ("PropertyPlantAndEquipmentNet",)),
        ("Goodwill", ("Goodwill",)),
        ("Total assets", ("Assets",)),
        ("Accounts payable", ("AccountsPayableCurrent",)),
        ("Current liabilities", ("LiabilitiesCurrent",)),
        ("Long-term debt", ("LongTermDebtNoncurrent", "LongTermDebt")),
        ("Total liabilities", ("Liabilities",)),
        ("Stockholders' equity", ("StockholdersEquity", "StockholdersEquityIncludingPortionAttributableToNoncontrollingInterest")),
    ],
    "Cash flow statement": [
        ("Operating cash flow", ("NetCashProvidedByUsedInOperatingActivities", "NetCashProvidedByUsedInOperatingActivitiesContinuingOperations")),
        ("Capital expenditures", ("PaymentsToAcquirePropertyPlantAndEquipment", "CapitalExpendituresIncurredButNotYetPaid")),
        ("Investing cash flow", ("NetCashProvidedByUsedInInvestingActivities", "NetCashProvidedByUsedInInvestingActivitiesContinuingOperations")),
        ("Financing cash flow", ("NetCashProvidedByUsedInFinancingActivities", "NetCashProvidedByUsedInFinancingActivitiesContinuingOperations")),
        ("Depreciation and amortization", ("DepreciationDepletionAndAmortization", "Depreciation", "DepreciationAmortizationAndAccretionNet")),
        ("Dividends paid", ("PaymentsOfDividends", "Dividends")),
    ],
}


class SecConfigurationError(RuntimeError):
    """SEC 신고 User-Agent가 없어 요청 자체를 금지할 때 사용한다."""


class SecRateLimitError(RuntimeError):
    """The durable SEC pacing/backoff gate refused an outbound request."""

    def __init__(self, message: str, *, retry_after_seconds: float):
        super().__init__(message)
        self.retry_after_seconds = max(float(retry_after_seconds), 0.0)


class SecRecoveryBlocked(SecRateLimitError):
    """A failed real SEC contact requires the isolated recovery probe."""


def _sec_state_path(data_root: str | Path | None = None) -> Path:
    root = Path(data_root) if data_root is not None else Path(get_settings().data_root)
    return root / "diagnostics" / "sec-outbound-state.json"


def _configured_sec_recovery_gid() -> int | None:
    raw = os.getenv(_SEC_RECOVERY_FILE_GID_ENV, "").strip()
    if not raw:
        if os.geteuid() == 0:
            return _SEC_DEFAULT_RECOVERY_FILE_GID
        return None
    try:
        gid = int(raw)
    except ValueError as exc:
        raise OSError(f"{_SEC_RECOVERY_FILE_GID_ENV} must be a numeric gid") from exc
    if gid < 0:
        raise OSError(f"{_SEC_RECOVERY_FILE_GID_ENV} must be non-negative")
    return gid


def _secure_sec_artifact(path: Path, *, mode: int = 0o640) -> None:
    """Keep SEC artifacts non-world-readable but host-auditable by one group.

    A non-root process must not attempt to chown/chmod a shared artifact owned
    by another UID (for example a foreign-UID lock or audit file in a shared
    mount); ownership reconciliation belongs to that file's owner.
    """
    if path.is_symlink():
        raise OSError(f"SEC artifact must not be a symlink: {path}")
    stat = path.stat()
    euid = os.geteuid()
    if euid != 0 and stat.st_uid != euid:
        return
    gid = _configured_sec_recovery_gid()
    if gid is not None and stat.st_gid != gid:
        os.chown(path, -1, gid)
    if (stat.st_mode & 0o777) != mode:
        os.chmod(path, mode)


def sec_cooldown_anchor(data_root: str | Path | None = None) -> Dict[str, Any]:
    """Return the executable 24-hour anchor decision for SEC operations.

    Only a real ``sent`` state written by this adapter is eligible. Historical
    pytest reconciliation records deliberately carry an invalidation marker;
    accepting their timestamp would postpone or admit an operational probe on
    mock traffic.
    """
    path = _sec_state_path(data_root)
    try:
        state = json.loads(path.read_text(encoding="utf-8"))
    except FileNotFoundError:
        return {
            "eligible": False,
            "reason": "state_missing",
            "recovery_probe_required": False,
            "ready": True,
            "state_path": str(path),
        }
    except (OSError, json.JSONDecodeError, TypeError):
        return {
            "eligible": False,
            "reason": "state_invalid",
            "recovery_probe_required": True,
            "ready": False,
            "state_path": str(path),
        }

    if not isinstance(state, dict):
        return {
            "eligible": False,
            "reason": "state_invalid",
            "recovery_probe_required": True,
            "ready": False,
            "state_path": str(path),
        }
    if (
        state.get("record_type") == "invalidated_test_anchor"
        or state.get("eligible") is False
        or state.get("eligible_for_cooldown") is False
    ):
        return {
            "eligible": False,
            "reason": "test_anchor_invalidated",
            "recovery_probe_required": False,
            "ready": True,
            "state_path": str(path),
        }

    raw_started_at = str(state.get("last_sent_at_utc") or "").strip()
    try:
        started_at = datetime.fromisoformat(raw_started_at.replace("Z", "+00:00"))
    except ValueError:
        return {
            "eligible": False,
            "reason": "sent_timestamp_invalid",
            "recovery_probe_required": True,
            "ready": False,
            "state_path": str(path),
        }
    if started_at.tzinfo is None:
        return {
            "eligible": False,
            "reason": "sent_timestamp_naive",
            "recovery_probe_required": True,
            "ready": False,
            "state_path": str(path),
        }
    started_at = started_at.astimezone(UTC)
    next_eligible_at = started_at.timestamp() + 24 * 60 * 60
    now_timestamp = datetime.now(UTC).timestamp()
    # States written before the recovery gate did not include the result.  They
    # are real contacts, and the current operational legacy state is the
    # unisolated ticker-map 403, so migration must fail closed rather than erase
    # the known recovery requirement.
    recovery_probe_required = bool(state.get("recovery_probe_required", True))
    return {
        "eligible": True,
        "reason": "actual_sent",
        "last_sent_at_utc": started_at.isoformat(),
        "next_eligible_at_utc": datetime.fromtimestamp(
            next_eligible_at, tz=UTC
        ).isoformat(),
        "ready": now_timestamp >= next_eligible_at,
        "retry_after_seconds": max(next_eligible_at - now_timestamp, 0.0),
        "recovery_probe_required": recovery_probe_required,
        "active_probe_origin": state.get("active_probe_origin"),
        "last_result": state.get("result"),
        "last_status_code": state.get("status_code"),
        "state_path": str(path),
    }


def _sec_recovery_admission(origin: str) -> Dict[str, Any]:
    decision = sec_cooldown_anchor()
    required = bool(decision.get("recovery_probe_required"))
    if not required:
        return {**decision, "allowed": True}

    is_probe = origin.startswith("maintenance_probe:")
    continuing_probe = is_probe and decision.get("active_probe_origin") == origin
    return {
        **decision,
        "allowed": bool(continuing_probe or (is_probe and decision.get("ready"))),
        "continuing_probe": continuing_probe,
    }


def mark_sec_recovery_probe_succeeded(data_root: str | Path | None = None) -> bool:
    """Open normal SEC admission only after the panel-level W2 verdict passed."""
    path = _sec_state_path(data_root)
    try:
        state = json.loads(path.read_text(encoding="utf-8"))
    except (FileNotFoundError, OSError, json.JSONDecodeError, TypeError):
        return False
    if not isinstance(state, dict):
        return False
    origin = str(state.get("origin") or "")
    if (
        not origin.startswith("maintenance_probe:")
        or state.get("result") != "http_ok"
        or not state.get("active_probe_origin")
    ):
        return False
    state["recovery_probe_required"] = False
    state["active_probe_origin"] = None
    state["recovery_completed_at_utc"] = datetime.now(UTC).isoformat()
    _write_json_atomic(path, state)
    return True


def _sec_endpoint_class(url: str) -> str:
    path = urlsplit(url).path.lower()
    if path.endswith(("/files/company_tickers.json", "/files/company_tickers_exchange.json")):
        return "ticker_map"
    if "/submissions/" in path:
        return "submissions"
    if "/api/xbrl/companyfacts/" in path:
        return "companyfacts"
    if "/archives/" in path:
        return "archives"
    return "other"


def _record_sec_outbound(
    url: str,
    *,
    outcome: str,
    origin: str,
    result: str,
    started_at: datetime | None = None,
    status_code: int | None = None,
    response_diagnostics: Dict[str, Any] | None = None,
) -> None:
    completed_utc = datetime.now(UTC)
    started_utc = started_at or completed_utc
    event = {
        "outcome": outcome,
        "origin": origin,
        "host": (urlsplit(url).hostname or "unknown").lower(),
        "endpoint_class": _sec_endpoint_class(url),
        "started_at_utc": started_utc.isoformat(),
        "started_at_kst": started_utc.astimezone(KST).isoformat(),
        "completed_at_utc": completed_utc.isoformat(),
        "completed_at_kst": completed_utc.astimezone(KST).isoformat(),
        "status_code": status_code,
        "result": result,
    }
    if response_diagnostics:
        event["response_diagnostics"] = response_diagnostics
    audit_dir = Path(get_settings().data_root) / "diagnostics"
    audit_dir.mkdir(parents=True, exist_ok=True)
    prior_recovery_required = bool(
        sec_cooldown_anchor().get("recovery_probe_required")
    )
    is_probe = origin.startswith("maintenance_probe:")
    rate_failure = status_code in {403, 429}
    recovery_probe_required = prior_recovery_required or rate_failure
    if is_probe and result != "http_ok":
        recovery_probe_required = True
    active_probe_origin = (
        origin if is_probe and result == "http_ok" and recovery_probe_required else None
    )
    with _SEC_AUDIT_LOCK:
        audit_path = audit_dir / "sec-outbound-audit.jsonl"
        _rotate_sec_audit(audit_path)
        with audit_path.open("a", encoding="utf-8") as handle:
            handle.write(json.dumps(event, ensure_ascii=True, separators=(",", ":")) + "\n")
            handle.flush()
            os.fsync(handle.fileno())
        _secure_sec_artifact(audit_path)
        if outcome == "sent":
            _write_json_atomic(
                audit_dir / "sec-outbound-state.json",
                {
                    "record_type": "sec_outbound_anchor",
                    "eligible_for_cooldown": True,
                    "last_sent_at_utc": started_utc.isoformat(),
                    "last_sent_at_kst": started_utc.astimezone(KST).isoformat(),
                    "origin": origin,
                    "host": event["host"],
                    "endpoint_class": event["endpoint_class"],
                    "status_code": status_code,
                    "result": result,
                    "recovery_probe_required": recovery_probe_required,
                    "active_probe_origin": active_probe_origin,
                    **(
                        {"response_diagnostics": response_diagnostics}
                        if response_diagnostics
                        else {}
                    ),
                },
            )


def _rotate_sec_audit(path: Path) -> None:
    """Rotate without dropping the current anchor or opening permissions."""
    try:
        if not path.exists() or path.stat().st_size < _SEC_AUDIT_MAX_BYTES:
            return
        for index in range(_SEC_AUDIT_ROTATIONS, 1, -1):
            source = path.with_name(f"{path.name}.{index - 1}")
            target = path.with_name(f"{path.name}.{index}")
            if source.exists():
                os.replace(source, target)
                _secure_sec_artifact(target)
        os.replace(path, path.with_name(f"{path.name}.1"))
        _secure_sec_artifact(path.with_name(f"{path.name}.1"))
        directory_fd = os.open(path.parent, os.O_RDONLY)
        try:
            os.fsync(directory_fd)
        finally:
            os.close(directory_fd)
    except OSError as exc:
        # Losing the audit chain is worse than refusing the outbound attempt.
        raise SecRecoveryBlocked(f"SEC audit rotation failed: {type(exc).__name__}") from exc


def _sec_headers() -> Dict[str, str]:
    user_agent = os.getenv(_SEC_USER_AGENT_ENV, "").strip()
    if not user_agent:
        raise SecConfigurationError(
            "SEC_API_USER_AGENT is required; anonymous SEC requests are forbidden because they can block the shared IP"
        )
    lowered = user_agent.lower()
    if any(marker in lowered for marker in ("mozilla/", "chrome/", "safari/", "firefox/")):
        raise SecConfigurationError(
            "SEC_API_USER_AGENT must identify this automated client; browser impersonation is forbidden"
        )
    if re.search(r"[^\s@]+@[^\s@]+\.[^\s@]+", user_agent) is None:
        raise SecConfigurationError(
            "SEC_API_USER_AGENT must include a monitored contact email"
        )
    return {
        "User-Agent": user_agent,
        "Accept-Encoding": "gzip, deflate",
    }


def _sec_response_body_class(status_code: int, body: str) -> str:
    lowered = body.lower()
    if "undeclared automated tool" in lowered:
        return "undeclared_automated_tool"
    if "request rate threshold exceeded" in lowered or "rate threshold" in lowered:
        return "rate_threshold"
    if "access denied" in lowered or "forbidden" in lowered:
        return "access_denied"
    if 200 <= status_code < 300:
        return "success"
    return "other_http_error"


def _sec_response_diagnostics(
    response: Any,
    *,
    request_headers: Dict[str, str],
    started_at: datetime,
) -> Dict[str, Any]:
    """Persist bounded, cookie-free evidence for SEC edge classification."""
    status_code = int(getattr(response, "status_code", 0) or 0)
    body = ""
    if not 200 <= status_code < 300:
        try:
            body = str(response.text or "")
        except Exception:  # pragma: no cover - defensive around third-party response objects
            body = ""
    compact_excerpt = re.sub(r"\s+", " ", body).strip()[:_SEC_DIAGNOSTIC_BODY_EXCERPT_LIMIT]
    raw_headers = getattr(response, "headers", {}) or {}
    safe_headers: Dict[str, str] = {}
    for raw_name, raw_value in raw_headers.items():
        name = str(raw_name).strip().lower()
        if name in _SEC_DIAGNOSTIC_RESPONSE_HEADERS or any(
            token in name for token in ("akamai", "trace", "reference", "request-id", "ray")
        ):
            safe_headers[name] = str(raw_value).strip()[:512]
    curl_version = getattr(response, "http_version", None)
    raw_version = getattr(getattr(response, "raw", None), "version", None)
    version = curl_version if curl_version is not None else raw_version
    http_version = {
        1: "HTTP/1.0",
        2: "HTTP/1.1",
        3: "HTTP/2",
        10: "HTTP/1.0",
        11: "HTTP/1.1",
        20: "HTTP/2",
        30: "HTTP/3",
    }.get(version, str(version) if version is not None else None)
    user_agent = request_headers.get("User-Agent", "")
    completed_at = datetime.now(UTC)
    diagnostics: Dict[str, Any] = {
        "classification": _sec_response_body_class(status_code, body),
        "elapsed_ms": max(int((completed_at - started_at).total_seconds() * 1000), 0),
        "http_version": http_version,
        "request_user_agent_sha256": hashlib.sha256(user_agent.encode()).hexdigest(),
        "request_user_agent_length": len(user_agent),
        "response_headers": dict(sorted(safe_headers.items())),
    }
    if body:
        diagnostics.update(
            {
                "body_bytes": len(body.encode("utf-8", errors="replace")),
                "body_sha256": hashlib.sha256(body.encode("utf-8", errors="replace")).hexdigest(),
                "body_excerpt": compact_excerpt,
            }
        )
    return diagnostics


def _sec_diagnostic_override_allowed(origin: str, recovery: Dict[str, Any]) -> bool:
    """Allow one diagnostic request only while the configured anchor is current."""
    if not origin.startswith("maintenance_probe:"):
        return False
    configured = os.getenv(_SEC_DIAGNOSTIC_OVERRIDE_ANCHOR_ENV, "").strip()
    actual = str(recovery.get("last_sent_at_utc") or "").strip()
    if not configured or not actual:
        return False
    try:
        configured_at = datetime.fromisoformat(configured.replace("Z", "+00:00")).astimezone(UTC)
        actual_at = datetime.fromisoformat(actual.replace("Z", "+00:00")).astimezone(UTC)
    except ValueError:
        return False
    return configured_at == actual_at and bool(recovery.get("recovery_probe_required"))


@contextmanager
def sec_recovery_cooldown_override() -> Iterator[None]:
    """Scope the exact-anchor transport-change override to one ops build."""
    token = _SEC_RECOVERY_COOLDOWN_OVERRIDE.set(True)
    try:
        yield
    finally:
        _SEC_RECOVERY_COOLDOWN_OVERRIDE.reset(token)


def _sec_http_get(url: str, *, headers: Dict[str, str], timeout: float) -> Any:
    """Send one SEC request with the request shape used by SEC EDGAR clients.

    The target host is explicit instead of relying on an HTTP client's implicit
    header.  The declared application/contact User-Agent remains the wire
    identity; no browser impersonation or generated browser headers are used.
    """
    host = (urlsplit(url).hostname or "").lower()
    if host not in {"www.sec.gov", "data.sec.gov"}:
        raise SecConfigurationError(f"unsupported SEC host: {host or 'missing'}")
    return requests.get(
        url,
        headers={**headers, "Host": host},
        timeout=timeout,
        allow_redirects=False,
    )


def _cache_path() -> Path:
    cache_dir = Path(get_settings().data_root) / "raw" / "sec"
    cache_dir.mkdir(parents=True, exist_ok=True)
    return cache_dir / "company_tickers.json"


def _companyfacts_cache_path(cik: str) -> Path:
    normalized = re.sub(r"\D", "", str(cik or "")).zfill(10)
    if not normalized.strip("0"):
        raise ValueError("SEC CIK is required")
    cache_dir = Path(get_settings().data_root) / "raw" / "sec" / "companyfacts"
    cache_dir.mkdir(parents=True, exist_ok=True)
    return cache_dir / f"CIK{normalized}.json"


def _submissions_cache_path(cik: str) -> Path:
    normalized = re.sub(r"\D", "", str(cik or "")).zfill(10)
    if not normalized.strip("0"):
        raise ValueError("SEC CIK is required")
    cache_dir = Path(get_settings().data_root) / "raw" / "sec" / "submissions"
    cache_dir.mkdir(parents=True, exist_ok=True)
    return cache_dir / f"CIK{normalized}.json"


def _write_json_atomic(path: Path, payload: Dict[str, Any]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    temporary = path.with_name(f".{path.name}.{os.getpid()}.{time.time_ns()}.tmp")
    try:
        with temporary.open("x", encoding="utf-8") as handle:
            json.dump(payload, handle, ensure_ascii=True, separators=(",", ":"))
            handle.flush()
            os.fsync(handle.fileno())
        _secure_sec_artifact(temporary)
        os.replace(temporary, path)
        directory_fd = os.open(path.parent, os.O_RDONLY)
        try:
            os.fsync(directory_fd)
        finally:
            os.close(directory_fd)
    finally:
        temporary.unlink(missing_ok=True)


def _sec_rate_paths(data_root: str | Path | None = None) -> tuple[Path, Path]:
    root = Path(data_root) if data_root is not None else Path(get_settings().data_root)
    diagnostics = root / "diagnostics"
    return diagnostics / "sec-egress-rate-state.json", diagnostics / ".sec-egress-rate.lock"


def _configured_sec_interval_seconds() -> float:
    raw = os.getenv("SEC_REQUEST_MIN_INTERVAL_SECONDS", "").strip()
    if not raw:
        return max(float(_SEC_REQUEST_MIN_INTERVAL_SECONDS), 0.0)
    try:
        seconds = float(raw)
    except ValueError as exc:
        raise SecConfigurationError(
            "SEC_REQUEST_MIN_INTERVAL_SECONDS must be numeric"
        ) from exc
    if not math.isfinite(seconds) or seconds < 1.0:
        raise SecConfigurationError(
            "SEC_REQUEST_MIN_INTERVAL_SECONDS must be at least 1.0 in production"
        )
    return seconds


def _utc_now() -> datetime:
    return datetime.now(UTC)


def _parse_rate_timestamp(value: Any) -> datetime | None:
    raw = str(value or "").strip()
    if not raw:
        return None
    try:
        parsed = datetime.fromisoformat(raw.replace("Z", "+00:00"))
    except ValueError:
        return None
    if parsed.tzinfo is None:
        return None
    return parsed.astimezone(UTC)


def _load_sec_rate_state(path: Path) -> Dict[str, Any]:
    try:
        payload = json.loads(path.read_text(encoding="utf-8"))
    except FileNotFoundError:
        return {"schema_version": 1, "failure_streak": 0}
    except (OSError, json.JSONDecodeError, TypeError) as exc:
        raise SecRateLimitError(
            "SEC persistent rate state is unreadable; outbound remains closed",
            retry_after_seconds=_SEC_TRANSIENT_BACKOFF_MAX_SECONDS,
        ) from exc
    if (
        not isinstance(payload, dict)
        or isinstance(payload.get("schema_version"), bool)
        or payload.get("schema_version") != 1
    ):
        raise SecRateLimitError(
            "SEC persistent rate state schema is invalid; outbound remains closed",
            retry_after_seconds=_SEC_TRANSIENT_BACKOFF_MAX_SECONDS,
        )
    for key in (
        "last_reserved_at_utc",
        "next_allowed_at_utc",
        "inflight_until_utc",
        "last_completed_at_utc",
        "backoff_until_utc",
    ):
        raw_timestamp = payload.get(key)
        if (
            raw_timestamp not in (None, "")
            and _parse_rate_timestamp(raw_timestamp) is None
        ):
            raise SecRateLimitError(
                f"SEC persistent rate state has an invalid {key}; outbound remains closed",
                retry_after_seconds=_SEC_TRANSIENT_BACKOFF_MAX_SECONDS,
            )
    return payload


@contextmanager
def _sec_persistent_rate_lock() -> Iterator[Path]:
    state_path, lock_path = _sec_rate_paths()
    lock_path.parent.mkdir(parents=True, exist_ok=True)
    nofollow = getattr(os, "O_NOFOLLOW", 0)
    try:
        descriptor = os.open(lock_path, os.O_RDONLY | nofollow)
    except FileNotFoundError:
        try:
            descriptor = os.open(
                lock_path,
                os.O_CREAT | os.O_EXCL | os.O_RDWR | nofollow,
                _SEC_LOCK_FILE_MODE,
            )
        except FileExistsError:
            descriptor = os.open(lock_path, os.O_RDONLY | nofollow)
    try:
        _secure_sec_artifact(lock_path, mode=_SEC_LOCK_FILE_MODE)
        fcntl.flock(descriptor, fcntl.LOCK_EX)
        yield state_path
    finally:
        try:
            fcntl.flock(descriptor, fcntl.LOCK_UN)
        finally:
            os.close(descriptor)


def _persistent_rate_retry_after(state: Dict[str, Any], now: datetime) -> float:
    candidates = [
        _parse_rate_timestamp(state.get("backoff_until_utc")),
        _parse_rate_timestamp(state.get("inflight_until_utc")),
    ]
    future = [value for value in candidates if value is not None and value > now]
    if not future:
        return 0.0
    return max((value - now).total_seconds() for value in future)


def _reserve_sec_rate_slot(
    state_path: Path,
    *,
    recovery_cooldown_override: bool = False,
) -> datetime:
    state = _load_sec_rate_state(state_path)
    now = _utc_now()
    interval = _configured_sec_interval_seconds()
    retry_after = _persistent_rate_retry_after(state, now)
    if retry_after > 0 and not recovery_cooldown_override:
        raise SecRateLimitError(
            "SEC request skipped while the persistent egress backoff is active",
            retry_after_seconds=retry_after,
        )
    next_allowed = _parse_rate_timestamp(state.get("next_allowed_at_utc"))
    if next_allowed is not None and next_allowed > now:
        time.sleep((next_allowed - now).total_seconds())
        now = max(_utc_now(), next_allowed)
    inflight_seconds = _SEC_REQUEST_TIMEOUT_SECONDS + interval
    reserved = {
        **state,
        "schema_version": 1,
        "last_reserved_at_utc": now.isoformat(),
        "next_allowed_at_utc": datetime.fromtimestamp(
            now.timestamp() + interval,
            tz=UTC,
        ).isoformat(),
        "inflight_until_utc": datetime.fromtimestamp(
            now.timestamp() + inflight_seconds,
            tz=UTC,
        ).isoformat(),
        "configured_min_interval_seconds": interval,
    }
    _write_json_atomic(state_path, reserved)
    return now


def _retry_after_header_seconds(response: Any, now: datetime) -> float:
    raw = str((getattr(response, "headers", {}) or {}).get("Retry-After") or "").strip()
    if not raw:
        return 0.0
    try:
        seconds = float(raw)
    except ValueError:
        try:
            target = parsedate_to_datetime(raw)
        except (TypeError, ValueError, OverflowError):
            return 0.0
        if target.tzinfo is None:
            target = target.replace(tzinfo=UTC)
        return max((target.astimezone(UTC) - now).total_seconds(), 0.0)
    return max(seconds, 0.0) if math.isfinite(seconds) else 0.0


def _complete_sec_rate_slot(
    state_path: Path,
    *,
    result: str,
    response: Any | None = None,
) -> None:
    state = _load_sec_rate_state(state_path)
    now = _utc_now()
    status_code = int(getattr(response, "status_code", 0) or 0) if response is not None else None
    previous_class = str(state.get("last_failure_class") or "")
    try:
        stored_streak = int(state.get("failure_streak") or 0)
    except (TypeError, ValueError, OverflowError):
        stored_streak = 0
    stored_streak = min(max(stored_streak, 0), 32)
    failure_class: str | None = None
    backoff_seconds = 0.0
    if status_code in {403, 429}:
        failure_class = "throttle"
        backoff_seconds = max(
            _SEC_RATE_BACKOFF_SECONDS,
            _retry_after_header_seconds(response, now),
        )
    elif response is None and result.startswith("transport_error:"):
        failure_class = "transport"
    elif status_code is not None and status_code >= 500:
        failure_class = "server"

    if failure_class in {"transport", "server"}:
        prior_streak = stored_streak if previous_class == failure_class else 0
        streak = prior_streak + 1
        backoff_seconds = min(
            _SEC_TRANSIENT_BACKOFF_BASE_SECONDS * (2 ** (streak - 1)),
            _SEC_TRANSIENT_BACKOFF_MAX_SECONDS,
        )
    elif failure_class == "throttle":
        streak = stored_streak + 1 if previous_class == failure_class else 1
    else:
        streak = 0

    completed = {
        **state,
        "schema_version": 1,
        "last_completed_at_utc": now.isoformat(),
        "last_result": result,
        "last_status_code": status_code,
        "failure_streak": streak,
        "last_failure_class": failure_class,
        "inflight_until_utc": None,
        "backoff_until_utc": (
            datetime.fromtimestamp(now.timestamp() + backoff_seconds, tz=UTC).isoformat()
            if backoff_seconds > 0
            else None
        ),
    }
    _write_json_atomic(state_path, completed)


def sec_rate_gate_status(data_root: str | Path | None = None) -> Dict[str, Any]:
    state_path, _ = _sec_rate_paths(data_root)
    try:
        state = _load_sec_rate_state(state_path)
    except SecRateLimitError as exc:
        return {
            "status": "blocked",
            "reason": "state_invalid",
            "retry_after_seconds": exc.retry_after_seconds,
        }
    now = _utc_now()
    retry_after = _persistent_rate_retry_after(state, now)
    next_allowed = _parse_rate_timestamp(state.get("next_allowed_at_utc"))
    spacing_wait = (
        max((next_allowed - now).total_seconds(), 0.0)
        if next_allowed is not None
        else 0.0
    )
    try:
        configured_interval = _configured_sec_interval_seconds()
    except SecConfigurationError as exc:
        return {
            "status": "blocked",
            "reason": "configuration_invalid",
            "detail": str(exc),
            "retry_after_seconds": retry_after,
        }
    try:
        failure_streak = max(int(state.get("failure_streak") or 0), 0)
    except (TypeError, ValueError, OverflowError):
        failure_streak = 0
    return {
        "status": "blocked" if retry_after > 0 else "ready",
        "retry_after_seconds": retry_after,
        "spacing_wait_seconds": spacing_wait,
        "configured_min_interval_seconds": configured_interval,
        "failure_streak": failure_streak,
        "last_failure_class": state.get("last_failure_class"),
        "last_status_code": state.get("last_status_code"),
        "last_reserved_at_utc": state.get("last_reserved_at_utc"),
        "last_completed_at_utc": state.get("last_completed_at_utc"),
        "next_allowed_at_utc": state.get("next_allowed_at_utc"),
        "backoff_until_utc": state.get("backoff_until_utc"),
    }


def _is_cache_stale(path: Path, refresh_days: int = _SEC_CACHE_REFRESH_DAYS) -> bool:
    if not path.exists():
        return True
    try:
        modified = datetime.fromtimestamp(path.stat().st_mtime)
    except Exception:
        return True
    return (datetime.now() - modified).days >= refresh_days


def _is_ticker_map_valid(data: Any) -> bool:
    if not isinstance(data, dict) or len(data) < _SEC_TICKER_MAP_MIN_ENTRIES:
        return False
    return all(
        isinstance(entry, dict)
        and str(entry.get("ticker") or "").strip()
        and str(entry.get("cik") or "").strip().isdigit()
        for entry in data.values()
    )


def _load_cached_company_tickers() -> Dict[str, Dict[str, Any]]:
    path = _cache_path()
    if not path.exists():
        return {}
    try:
        payload = json.loads(path.read_text(encoding="utf-8"))
    except Exception as exc:
        logger.warning("SEC ticker-map cache is unreadable and will be refreshed: %s", exc)
        return {}
    if not _is_ticker_map_valid(payload):
        logger.warning(
            "SEC ticker-map cache rejected: expected at least %s valid entries, got %s",
            _SEC_TICKER_MAP_MIN_ENTRIES,
            len(payload) if isinstance(payload, dict) else 0,
        )
        return {}
    return payload


def _save_cached_company_tickers(data: Dict[str, Dict[str, Any]]) -> None:
    if not _is_ticker_map_valid(data):
        raise ValueError(
            f"refusing to cache partial SEC ticker map ({len(data)} < {_SEC_TICKER_MAP_MIN_ENTRIES})"
        )
    _write_json_atomic(_cache_path(), data)


def _is_sec_rate_threshold_response(response: Any) -> bool:
    if response.status_code == 429:
        return True
    if response.status_code != 403:
        return False
    body = (response.text or "").lower()
    return "request rate threshold exceeded" in body or "rate threshold" in body


def _request(
    url: str,
    *,
    recovery_cooldown_override: bool = False,
) -> Any:
    allowed, origin = source_maintenance.outbound_allowed("sec")
    if not allowed:
        _record_sec_outbound(
            url,
            outcome="skipped",
            origin=origin,
            result="maintenance_cache_only",
        )
        raise SourceMaintenanceBlocked("SEC outbound is cache-only during source maintenance")
    try:
        headers = _sec_headers()
    except SecConfigurationError:
        _record_sec_outbound(url, outcome="skipped", origin=origin, result="configuration")
        raise
    recovery = _sec_recovery_admission(origin)
    override_requested = (
        recovery_cooldown_override or _SEC_RECOVERY_COOLDOWN_OVERRIDE.get()
    )
    exact_anchor_override = override_requested and _sec_diagnostic_override_allowed(
        origin, recovery
    )
    if not recovery.get("allowed") and not exact_anchor_override:
        result = (
            "recovery_cooldown"
            if origin.startswith("maintenance_probe:")
            else "recovery_probe_required"
        )
        _record_sec_outbound(url, outcome="skipped", origin=origin, result=result)
        raise SecRecoveryBlocked(
            "SEC outbound is cache-only until the isolated recovery probe is eligible and succeeds",
            retry_after_seconds=float(recovery.get("retry_after_seconds") or 0.0),
        )
    with _SEC_HTTP_LOCK:
        with _sec_persistent_rate_lock() as rate_state_path:
            # A caller may have passed the first admission check and waited for
            # another request. Re-read both gates under the global file lock so
            # the first 403/429 or maintenance transition stops queued callers.
            allowed, locked_origin = source_maintenance.outbound_allowed("sec")
            if not allowed or locked_origin != origin:
                _record_sec_outbound(
                    url,
                    outcome="skipped",
                    origin=locked_origin,
                    result="maintenance_cache_only",
                )
                raise SourceMaintenanceBlocked(
                    "SEC outbound changed to cache-only before the rate slot opened"
                )
            recovery = _sec_recovery_admission(origin)
            exact_anchor_override = (
                override_requested
                and _sec_diagnostic_override_allowed(origin, recovery)
            )
            if not recovery.get("allowed") and not exact_anchor_override:
                result = (
                    "recovery_cooldown"
                    if origin.startswith("maintenance_probe:")
                    else "recovery_probe_required"
                )
                _record_sec_outbound(url, outcome="skipped", origin=origin, result=result)
                raise SecRecoveryBlocked(
                    "SEC outbound became cache-only while waiting for the global rate slot",
                    retry_after_seconds=float(recovery.get("retry_after_seconds") or 0.0),
                )
            try:
                _reserve_sec_rate_slot(
                    rate_state_path,
                    recovery_cooldown_override=exact_anchor_override,
                )
            except SecConfigurationError:
                _record_sec_outbound(
                    url,
                    outcome="skipped",
                    origin=origin,
                    result="configuration",
                )
                raise
            except SecRateLimitError:
                _record_sec_outbound(
                    url,
                    outcome="skipped",
                    origin=origin,
                    result="persistent_rate_backoff",
                )
                raise
            if origin.startswith("maintenance_probe:"):
                try:
                    source_maintenance.authorize_probe_endpoint(
                        "sec",
                        _sec_endpoint_class(url),
                    )
                except Exception:
                    _complete_sec_rate_slot(
                        rate_state_path,
                        result="authorization_error",
                    )
                    raise
            started_at = _utc_now()
            try:
                response = _sec_http_get(
                    url,
                    headers=headers,
                    timeout=_SEC_REQUEST_TIMEOUT_SECONDS,
                )
            except Exception as exc:
                result = f"transport_error:{type(exc).__name__}"
                record_credential_observation(
                    "sec-client-identity", "business", "transport_failure"
                )
                try:
                    _record_sec_outbound(
                        url,
                        outcome="sent",
                        origin=origin,
                        result=result,
                        started_at=started_at,
                    )
                finally:
                    _complete_sec_rate_slot(rate_state_path, result=result)
                raise
            result = "http_ok" if 200 <= response.status_code < 300 else "http_error"
            record_credential_observation(
                "sec-client-identity",
                "business",
                "success" if result == "http_ok" else "http_failure",
            )
            response_diagnostics = _sec_response_diagnostics(
                response,
                request_headers=headers,
                started_at=started_at,
            )
            try:
                _record_sec_outbound(
                    url,
                    outcome="sent",
                    origin=origin,
                    result=result,
                    started_at=started_at,
                    status_code=response.status_code,
                    response_diagnostics=response_diagnostics,
                )
            finally:
                _complete_sec_rate_slot(
                    rate_state_path,
                    result=result,
                    response=response,
                )
            if _is_sec_rate_threshold_response(response):
                retry_after = max(
                    _SEC_RATE_BACKOFF_SECONDS,
                    _retry_after_header_seconds(response, _utc_now()),
                )
                raise SecRateLimitError(
                    f"SEC rate threshold exceeded (HTTP {response.status_code})",
                    retry_after_seconds=retry_after,
                )
            response.raise_for_status()
            return response


def _request_json(
    url: str,
    *,
    recovery_cooldown_override: bool = False,
) -> Dict[str, Any]:
    payload = _request(
        url,
        recovery_cooldown_override=recovery_cooldown_override,
    ).json()
    return payload if isinstance(payload, dict) else {}


def _request_text(url: str) -> str:
    return _request(url).text


def _is_companyfacts_valid(payload: Any, cik: str) -> bool:
    if not isinstance(payload, dict) or not isinstance(payload.get("facts"), dict) or not payload["facts"]:
        return False
    expected = re.sub(r"\D", "", str(cik or "")).lstrip("0")
    actual = re.sub(r"\D", "", str(payload.get("cik") or "")).lstrip("0")
    return not actual or actual == expected


def _load_cached_companyfacts(path: Path, cik: str) -> Dict[str, Any]:
    if not path.exists():
        return {}
    try:
        payload = json.loads(path.read_text(encoding="utf-8"))
    except Exception as exc:
        logger.warning("SEC companyfacts cache is unreadable for CIK%s: %s", cik, exc)
        return {}
    if not _is_companyfacts_valid(payload, cik):
        logger.warning("SEC companyfacts cache rejected for CIK%s: invalid or mismatched payload", cik)
        return {}
    return payload


def _is_cache_fresh(path: Path, ttl_seconds: float) -> bool:
    if not path.exists():
        return False
    try:
        return max(time.time() - path.stat().st_mtime, 0.0) < ttl_seconds
    except OSError:
        return False


def _request_companyfacts(cik: str, *, force_refresh: bool = False) -> Dict[str, Any]:
    normalized = re.sub(r"\D", "", str(cik or "")).zfill(10)
    path = _companyfacts_cache_path(normalized)
    with _SEC_COMPANYFACTS_LOCK:
        cached = _load_cached_companyfacts(path, normalized)
        if cached and not force_refresh and _is_cache_fresh(path, _SEC_COMPANYFACTS_CACHE_TTL_SECONDS):
            return cached
        try:
            payload = _request_json(_SEC_COMPANYFACTS_URL.format(cik=normalized))
        except Exception as exc:
            if cached:
                logger.warning("SEC companyfacts refresh failed for CIK%s; using valid stale cache: %s", normalized, exc)
                return cached
            raise
        if not _is_companyfacts_valid(payload, normalized):
            if cached:
                logger.warning("SEC companyfacts refresh was invalid for CIK%s; using valid stale cache", normalized)
                return cached
            raise ValueError(f"SEC companyfacts payload is invalid for CIK{normalized}")
        _write_json_atomic(path, payload)
        return payload


def _request_submissions(cik: str, *, force_refresh: bool = False) -> Dict[str, Any]:
    normalized = re.sub(r"\D", "", str(cik or "")).zfill(10)
    path = _submissions_cache_path(normalized)
    cached: Dict[str, Any] = {}
    if path.exists():
        try:
            candidate = json.loads(path.read_text(encoding="utf-8"))
            if isinstance(candidate, dict) and isinstance(candidate.get("filings"), dict):
                cached = candidate
        except (OSError, json.JSONDecodeError, TypeError):
            cached = {}
    if cached and not force_refresh and _is_cache_fresh(path, _SEC_SUBMISSIONS_CACHE_TTL_SECONDS):
        return cached
    try:
        payload = _request_json(_SEC_SUBMISSIONS_URL.format(cik=normalized))
    except Exception:
        if cached:
            return cached
        raise
    if not isinstance(payload.get("filings"), dict):
        if cached:
            return cached
        raise ValueError(f"SEC submissions payload is invalid for CIK{normalized}")
    _write_json_atomic(path, payload)
    return payload


def _normalize_us_ticker(ticker: str) -> str:
    normalized = (ticker or "").strip().upper()
    if any(normalized.endswith(suffix) for suffix in _US_EXCHANGE_SUFFIXES):
        normalized = normalized.split(".", 1)[0]
    else:
        normalized = normalized.replace(".", "-")
    return normalized


def _parse_date(raw: str) -> Optional[datetime]:
    value = (raw or "").strip()
    if not value:
        return None
    for fmt in ("%Y-%m-%d", "%Y%m%d"):
        try:
            return datetime.strptime(value, fmt)
        except ValueError:
            continue
    return None


def _parse_company_ticker_map(payload: Any) -> Dict[str, Dict[str, Any]]:
    mapping: Dict[str, Dict[str, Any]] = {}
    if (
        isinstance(payload, dict)
        and isinstance(payload.get("fields"), list)
        and isinstance(payload.get("data"), list)
    ):
        fields = [str(field).strip().lower() for field in payload["fields"]]
        try:
            cik_index = fields.index("cik")
            ticker_index = fields.index("ticker")
        except ValueError:
            return {}
        name_index = fields.index("name") if "name" in fields else None
        for row in payload["data"]:
            if not isinstance(row, list) or max(cik_index, ticker_index) >= len(row):
                continue
            ticker = str(row[ticker_index] or "").strip().upper()
            cik = str(row[cik_index] or "").strip()
            if not ticker or not cik.isdigit():
                continue
            title = (
                str(row[name_index] or "").strip()
                if name_index is not None and name_index < len(row)
                else ""
            )
            mapping[ticker] = {
                "ticker": ticker,
                "title": title or ticker,
                "cik": cik.zfill(10),
            }
        return mapping
    if isinstance(payload, dict):
        entries: Iterable[Any] = payload.values()
    elif isinstance(payload, list):
        entries = payload
    else:
        entries = ()
    for entry in entries:
        if not isinstance(entry, dict):
            continue
        ticker = str(entry.get("ticker") or "").strip().upper()
        cik = str(entry.get("cik_str") or "").strip()
        if not ticker or not cik:
            continue
        mapping[ticker] = {
            "ticker": ticker,
            "title": entry.get("title") or ticker,
            "cik": cik.zfill(10),
        }
    return mapping


def diagnose_company_ticker_map_request() -> Dict[str, Any]:
    """Request and validate the map once without changing the production cache."""
    payload = _request_json(
        _SEC_COMPANY_TICKERS_URL,
        recovery_cooldown_override=True,
    )
    mapping = _parse_company_ticker_map(payload)
    return {
        "entries": len(mapping),
        "valid": _is_ticker_map_valid(mapping),
        "aapl_cik_present": bool((mapping.get("AAPL") or {}).get("cik")),
        "msft_cik_present": bool((mapping.get("MSFT") or {}).get("cik")),
    }


def mark_sec_recovery_diagnostic_completed(
    data_root: str | Path | None = None,
) -> bool:
    """End a successful transport diagnostic without opening normal admission."""
    path = _sec_state_path(data_root)
    try:
        state = json.loads(path.read_text(encoding="utf-8"))
    except (FileNotFoundError, OSError, json.JSONDecodeError, TypeError):
        return False
    if not isinstance(state, dict) or state.get("result") != "http_ok":
        return False
    state["recovery_probe_required"] = True
    state["active_probe_origin"] = None
    state["diagnostic_completed_at_utc"] = datetime.now(UTC).isoformat()
    _write_json_atomic(path, state)
    return True


def _ensure_company_ticker_map(force_refresh: bool = False, *, raise_on_failure: bool = False) -> dict[str, dict[str, Any]]:
    with _SEC_TICKER_MAP_LOCK:
        path = _cache_path()
        cached = _load_cached_company_tickers()
        if cached and not force_refresh and not _is_cache_stale(path):
            return cached
        try:
            payload = _request_json(_SEC_COMPANY_TICKERS_URL)
        except Exception as exc:
            if cached:
                logger.warning("SEC ticker-map refresh failed; using valid stale cache: %s", exc)
                return cached
            if raise_on_failure:
                raise
            logger.warning("SEC ticker-map refresh failed without valid cache: %s", exc)
            return {}

        mapping = _parse_company_ticker_map(payload)
        if not _is_ticker_map_valid(mapping):
            logger.warning(
                "SEC ticker-map refresh rejected as partial: %s entries (minimum %s)",
                len(mapping),
                _SEC_TICKER_MAP_MIN_ENTRIES,
            )
            if raise_on_failure and not cached:
                raise ValueError("SEC ticker map is incomplete")
            return cached
        _save_cached_company_tickers(mapping)
        return mapping


def _resolve_company_meta(ticker: str, *, raise_on_failure: bool = False) -> dict[str, Any] | None:
    mapping = _ensure_company_ticker_map(raise_on_failure=True) if raise_on_failure else _ensure_company_ticker_map()
    return mapping.get(_normalize_us_ticker(ticker))


def _recent_filing_rows(submissions_payload: Dict[str, Any]) -> List[Dict[str, Any]]:
    recent = ((submissions_payload or {}).get("filings") or {}).get("recent") or {}
    if not recent:
        return []
    column_names = list(recent.keys())
    total = len(recent.get("accessionNumber") or [])
    rows: List[Dict[str, Any]] = []
    for idx in range(total):
        row = {column: (recent.get(column) or [None] * total)[idx] for column in column_names}
        rows.append(row)
    return rows


def _find_latest_filing(
    ticker: str,
    form_prefixes: Iterable[str],
    curr_date: Optional[str] = None,
) -> Optional[Dict[str, Any]]:
    company_meta = _resolve_company_meta(ticker)
    if not company_meta:
        return None
    try:
        payload = _request_submissions(company_meta["cik"])
    except Exception as exc:
        logger.warning("SEC submissions fetch failed for %s: %s", ticker, exc)
        return None

    prefixes = tuple(prefix.upper() for prefix in form_prefixes)
    cutoff = _parse_date(curr_date) if curr_date else None
    candidates: List[Dict[str, Any]] = []
    for row in _recent_filing_rows(payload):
        form = str(row.get("form") or "").upper()
        if not form.startswith(prefixes):
            continue
        filing_date = _parse_date(str(row.get("filingDate") or ""))
        if cutoff and filing_date and filing_date > cutoff:
            continue
        row["_company_meta"] = company_meta
        candidates.append(row)
    candidates.sort(
        key=lambda row: (
            row.get("filingDate") or "",
            row.get("acceptanceDateTime") or "",
            row.get("accessionNumber") or "",
        ),
        reverse=True,
    )
    return candidates[0] if candidates else None


def _filing_document_url(filing_row: Dict[str, Any]) -> Optional[str]:
    company_meta = filing_row.get("_company_meta") or {}
    cik = str(company_meta.get("cik") or "").lstrip("0")
    accession = str(filing_row.get("accessionNumber") or "")
    primary_document = str(filing_row.get("primaryDocument") or "")
    if not cik or not accession or not primary_document:
        return None
    accession_no_dashes = accession.replace("-", "")
    return f"{_SEC_ARCHIVES_BASE}/{cik}/{accession_no_dashes}/{primary_document}"


def _clean_text(text: str) -> str:
    normalized = html.unescape(text or "")
    normalized = re.sub(r"\s+", " ", normalized)
    return normalized.strip()


def _looks_like_heading(text: str, tag_name: str) -> bool:
    upper = text.upper()
    if tag_name in {"h1", "h2", "h3", "h4", "h5", "h6"}:
        return True
    if len(text) > 180:
        return False
    return any(
        [
            bool(re.match(r"^(ITEM|PART)\s+[0-9A-Z]", upper)),
            bool(re.match(r"^NOTE\s+[0-9A-Z]", upper)),
            "NOTES TO CONSOLIDATED" in upper,
            "MANAGEMENT'S DISCUSSION" in upper,
            "QUANTITATIVE AND QUALITATIVE DISCLOSURES" in upper,
            "RISK FACTORS" in upper,
        ]
    )


def _score_paragraph(text: str, heading: str = "") -> int:
    haystack = f"{heading} {text}".lower()
    score = 0
    for keyword in _FILING_PRIORITY_KEYWORDS:
        if keyword in haystack:
            score += 4
    if len(text) > 220:
        score += 1
    if any(ch.isdigit() for ch in text):
        score += 1
    return score


def _ordered_blocks_from_html(html_text: str) -> List[Dict[str, str]]:
    soup = BeautifulSoup(html_text, "html.parser")
    for tag in soup(["script", "style", "noscript", "svg", "img", "table"]):
        tag.decompose()

    blocks: List[Dict[str, str]] = []
    for element in soup.find_all(["h1", "h2", "h3", "h4", "h5", "h6", "b", "strong", "p", "li"]):
        text = _clean_text(element.get_text(" ", strip=True))
        if len(text) < 30:
            continue
        kind = "heading" if _looks_like_heading(text, element.name) else "paragraph"
        blocks.append({"kind": kind, "text": text})
    return blocks


def _is_note_heading(text: str) -> bool:
    upper = text.upper()
    return bool(re.match(r"^NOTE\s+[0-9A-Z]", upper)) or "NOTES TO CONSOLIDATED" in upper


def _is_stop_heading(text: str) -> bool:
    upper = text.upper()
    return bool(re.match(r"^(ITEM|PART)\s+[0-9A-Z]", upper)) or "MANAGEMENT'S DISCUSSION" in upper


def _extract_note_sections(blocks: List[Dict[str, str]]) -> Dict[str, List[str]]:
    sections: Dict[str, List[str]] = {}
    notes_started = False
    current_heading: Optional[str] = None

    for block in blocks:
        text = block["text"]
        if block["kind"] == "heading":
            if _is_note_heading(text):
                notes_started = True
                current_heading = text
                sections.setdefault(current_heading, [])
                continue
            if notes_started:
                if _is_stop_heading(text):
                    break
                if len(text) <= 180:
                    current_heading = text
                    sections.setdefault(current_heading, [])
                    continue
        elif notes_started and current_heading and len(text) >= 60:
            sections[current_heading].append(text)

    if sections:
        return sections

    fallback_paragraphs = [
        block["text"]
        for block in blocks
        if block["kind"] == "paragraph" and _score_paragraph(block["text"]) >= 10
    ]
    if fallback_paragraphs:
        return {"Unlabeled filing note-like disclosures": fallback_paragraphs}
    return {}


def _fiscal_period_rank(value: str) -> int:
    return {"FY": 5, "Q4": 4, "Q3": 3, "Q2": 2, "Q1": 1}.get((value or "").strip().upper(), 0)


def _companyfacts_rows(payload: Dict[str, Any], concept_names: Iterable[str]) -> List[Dict[str, Any]]:
    facts = (payload or {}).get("facts") or {}
    taxonomies = [facts.get("us-gaap") or {}, facts.get("dei") or {}]
    rows: List[Dict[str, Any]] = []
    for taxonomy_name, taxonomy in (("us-gaap", taxonomies[0]), ("dei", taxonomies[1])):
        if not isinstance(taxonomy, dict):
            continue
        for concept_name in concept_names:
            concept_payload = taxonomy.get(concept_name) or {}
            units = concept_payload.get("units") or {}
            if not isinstance(units, dict):
                continue
            for unit_name, entries in units.items():
                if not isinstance(entries, list):
                    continue
                for entry in entries:
                    if not isinstance(entry, dict):
                        continue
                    row = dict(entry)
                    row["_taxonomy"] = taxonomy_name
                    row["_concept"] = concept_name
                    row["_unit"] = str(unit_name)
                    rows.append(row)
    return rows


def _fact_sort_key(row: Dict[str, Any]) -> tuple[Any, ...]:
    end_date = _parse_date(str(row.get("end") or "")) or datetime.min
    filed_date = _parse_date(str(row.get("filed") or "")) or datetime.min
    try:
        fiscal_year = int(row.get("fy") or 0)
    except Exception:
        fiscal_year = 0
    return (
        1 if not str(row.get("frame") or "").strip() else 0,
        fiscal_year,
        _fiscal_period_rank(str(row.get("fp") or "")),
        end_date,
        filed_date,
    )


def _select_filing_fact_row(
    rows: List[Dict[str, Any]],
    filing: Dict[str, Any],
    curr_date: Optional[str] = None,
) -> Optional[Dict[str, Any]]:
    if not rows:
        return None
    target_accn = str(filing.get("accessionNumber") or "").strip()
    target_form = str(filing.get("form") or "").strip().upper()
    target_filed = str(filing.get("filingDate") or "").strip()
    cutoff = _parse_date(curr_date) if curr_date else None

    eligible: List[Dict[str, Any]] = []
    for row in rows:
        form = str(row.get("form") or "").strip().upper()
        if form not in {"10-Q", "10-K"}:
            continue
        filed_date = _parse_date(str(row.get("filed") or ""))
        if cutoff and filed_date and filed_date > cutoff:
            continue
        eligible.append(row)

    exact_accn = [row for row in eligible if target_accn and str(row.get("accn") or "").strip() == target_accn]
    same_filed = [
        row
        for row in eligible
        if target_filed
        and str(row.get("filed") or "").strip() == target_filed
        and str(row.get("form") or "").strip().upper() == target_form
    ]
    same_form = [row for row in eligible if target_form and str(row.get("form") or "").strip().upper() == target_form]
    pool = exact_accn or same_filed or same_form or eligible
    if not pool:
        return None
    return sorted(pool, key=_fact_sort_key, reverse=True)[0]


def _select_previous_fact_row(rows: List[Dict[str, Any]], current_row: Dict[str, Any]) -> Optional[Dict[str, Any]]:
    current_end = _parse_date(str(current_row.get("end") or ""))
    current_filed = _parse_date(str(current_row.get("filed") or ""))
    current_form = str(current_row.get("form") or "").strip().upper()
    current_unit = str(current_row.get("_unit") or "").strip()
    current_concept = str(current_row.get("_concept") or "").strip()

    candidates: List[Dict[str, Any]] = []
    for row in rows:
        if row is current_row:
            continue
        if str(row.get("_concept") or "").strip() != current_concept:
            continue
        if str(row.get("_unit") or "").strip() != current_unit:
            continue
        form = str(row.get("form") or "").strip().upper()
        if form not in {"10-Q", "10-K"}:
            continue
        end_date = _parse_date(str(row.get("end") or ""))
        filed_date = _parse_date(str(row.get("filed") or ""))
        if current_end and end_date and end_date >= current_end:
            continue
        if current_filed and filed_date and filed_date >= current_filed:
            continue
        candidates.append(row)

    same_form = [row for row in candidates if str(row.get("form") or "").strip().upper() == current_form]
    pool = same_form or candidates
    if not pool:
        return None
    return sorted(pool, key=_fact_sort_key, reverse=True)[0]


def _format_fact_value(value: Any, unit: str) -> str:
    try:
        numeric = float(value)
    except Exception:
        return str(value) if value not in (None, "") else "-"
    normalized_unit = (unit or "").strip().lower()
    if normalized_unit.startswith("usd"):
        if "/shares" in normalized_unit:
            return f"${numeric:,.2f}/share"
        if numeric.is_integer():
            return f"${int(numeric):,}"
        return f"${numeric:,.2f}"
    if normalized_unit == "shares":
        return f"{numeric:,.0f} shares"
    if numeric.is_integer():
        return f"{int(numeric):,} {unit}".strip()
    return f"{numeric:,.2f} {unit}".strip()


def get_official_filing_body(
    ticker: str,
    curr_date: Optional[str] = None,
    form_types: Iterable[str] = ("10-Q", "10-K", "8-K"),
    max_headings: int = 12,
    max_paragraphs: int = 18,
) -> str:
    filing = _find_latest_filing(ticker, form_types, curr_date)
    if not filing:
        return f"<SEC filing body unavailable: no recent {'/'.join(form_types)} filing found for {ticker}>"
    document_url = _filing_document_url(filing)
    if not document_url:
        return f"<SEC filing body unavailable: could not build filing URL for {ticker}>"
    try:
        filing_html = _request_text(document_url)
    except Exception as exc:
        logger.warning("SEC filing body download failed for %s: %s", ticker, exc)
        return f"<SEC filing body unavailable: {type(exc).__name__}>"

    blocks = _ordered_blocks_from_html(filing_html)
    headings = [block["text"] for block in blocks if block["kind"] == "heading"][:max_headings]
    paragraphs = [block["text"] for block in blocks if block["kind"] == "paragraph"]
    scored = sorted(paragraphs, key=lambda text: (_score_paragraph(text), len(text)), reverse=True)
    selected_paragraphs = scored[:max_paragraphs]

    lines = [
        f"## Official SEC filing body snapshot for {ticker}",
        f"- Form: {filing.get('form') or '?'}",
        f"- Filing date: {filing.get('filingDate') or '?'}",
        f"- Accession no: {filing.get('accessionNumber') or '?'}",
        f"- Source: {document_url}",
        "",
        "### Headings discovered",
    ]
    for heading in headings:
        lines.append(f"- {heading}")
    lines.append("")
    lines.append("### Prioritized body paragraphs")
    for paragraph in selected_paragraphs:
        lines.append(f"- {paragraph}")
    return "\n".join(lines).strip()


def _sha256_file(path: Path) -> str | None:
    try:
        digest = hashlib.sha256()
        with path.open("rb") as handle:
            for block in iter(lambda: handle.read(1024 * 1024), b""):
                digest.update(block)
        return digest.hexdigest()
    except OSError:
        return None


def sec_recovery_file_evidence(
    data_root: str | Path | None = None,
) -> Dict[str, Any]:
    """Return non-secret durable control-plane evidence for an operator verdict."""
    root = Path(data_root) if data_root is not None else Path(get_settings().data_root)
    diagnostics = root / "diagnostics"
    state_path = diagnostics / "sec-outbound-state.json"
    audit_path = diagnostics / "sec-outbound-audit.jsonl"
    rate_state_path, rate_lock_path = _sec_rate_paths(root)
    audit_paths = [
        audit_path.with_name(f"{audit_path.name}.{index}")
        for index in range(_SEC_AUDIT_ROTATIONS, 0, -1)
    ] + [audit_path]
    chain = hashlib.sha256()
    chain_members: list[str] = []
    for candidate in audit_paths:
        digest = _sha256_file(candidate)
        if digest is None:
            continue
        relative = candidate.name
        chain.update(relative.encode())
        chain.update(b"\0")
        chain.update(digest.encode())
        chain.update(b"\n")
        chain_members.append(relative)

    def mode(path: Path) -> str | None:
        try:
            return oct(path.stat().st_mode & 0o777)
        except OSError:
            return None

    return {
        "state_sha256": _sha256_file(state_path),
        "audit_sha256": _sha256_file(audit_path),
        "audit_chain_sha256": chain.hexdigest() if chain_members else None,
        "audit_chain_members": chain_members,
        "state_mode": mode(state_path),
        "audit_mode": mode(audit_path),
        "rate_state_sha256": _sha256_file(rate_state_path),
        "rate_state_mode": mode(rate_state_path),
        "rate_lock_mode": mode(rate_lock_path),
    }


def harden_sec_recovery_file_permissions(
    data_root: str | Path | None = None,
) -> Dict[str, Any]:
    """Enforce the durable SEC control-plane file contract at startup.

    Legacy files can predate the atomic writer that creates new artifacts with
    ``0640`` (``0660`` for the shared rate lock).  A recovery probe must not be
    the first operation that closes those permissions, so startup reconciles
    modes without rewriting content, timestamps, or the outbound anchor.
    Permission failures for files owned by this process (or when running as
    root) are deliberately propagated: starting with a world-readable recovery
    ledger is not safe.  When running non-root, files owned by another UID are
    left untouched so their owner can reconcile them.
    """
    root = Path(data_root) if data_root is not None else Path(get_settings().data_root)
    diagnostics = root / "diagnostics"
    audit_path = diagnostics / "sec-outbound-audit.jsonl"
    candidates = [
        diagnostics / "sec-outbound-state.json",
        diagnostics / "sec-egress-rate-state.json",
        diagnostics / ".sec-egress-rate.lock",
        audit_path,
        *[
            audit_path.with_name(f"{audit_path.name}.{index}")
            for index in range(1, _SEC_AUDIT_ROTATIONS + 1)
        ],
    ]
    hardened: list[str] = []
    for path in candidates:
        if not path.exists():
            continue
        mode = (
            _SEC_LOCK_FILE_MODE
            if path.name == ".sec-egress-rate.lock"
            else 0o640
        )
        before = (path.stat().st_mode & 0o777, path.stat().st_gid)
        _secure_sec_artifact(path, mode=mode)
        after = (path.stat().st_mode & 0o777, path.stat().st_gid)
        if before != after:
            hardened.append(path.name)
    return {
        "checked": [path.name for path in candidates if path.exists()],
        "hardened": hardened,
    }


def sec_recovery_preflight(
    expected_last_sent_at_utc: str,
    data_root: str | Path | None = None,
) -> Dict[str, Any]:
    """Reconcile the durable state with the latest actual outbound audit row."""
    root = Path(data_root) if data_root is not None else Path(get_settings().data_root)
    diagnostics = root / "diagnostics"
    state_path = diagnostics / "sec-outbound-state.json"
    audit_path = diagnostics / "sec-outbound-audit.jsonl"
    try:
        state = json.loads(state_path.read_text(encoding="utf-8"))
        audit_paths = [
            audit_path.with_name(f"{audit_path.name}.{index}")
            for index in range(_SEC_AUDIT_ROTATIONS, 0, -1)
        ] + [audit_path]
        lines = [
            line
            for candidate in audit_paths
            if candidate.exists()
            for line in candidate.read_text(encoding="utf-8").splitlines()
        ]
    except (OSError, json.JSONDecodeError, TypeError) as exc:
        return {"ok": False, "reason": f"state_or_audit_unreadable:{type(exc).__name__}"}
    actual_rows: list[Dict[str, Any]] = []
    for line in lines:
        try:
            event = json.loads(line)
        except (json.JSONDecodeError, TypeError):
            continue
        if isinstance(event, dict) and event.get("outcome") == "sent":
            actual_rows.append(event)
    if not actual_rows or not isinstance(state, dict):
        return {"ok": False, "reason": "actual_anchor_missing"}
    latest = actual_rows[-1]
    state_at = str(state.get("last_sent_at_utc") or "")
    audit_at = str(latest.get("started_at_utc") or "")
    try:
        normalized_expected = datetime.fromisoformat(
            expected_last_sent_at_utc.replace("Z", "+00:00")
        ).astimezone(UTC)
        normalized_state = datetime.fromisoformat(state_at.replace("Z", "+00:00")).astimezone(UTC)
        normalized_audit = datetime.fromisoformat(audit_at.replace("Z", "+00:00")).astimezone(UTC)
    except ValueError:
        return {"ok": False, "reason": "anchor_timestamp_invalid"}
    if normalized_state != normalized_audit or normalized_state != normalized_expected:
        return {
            "ok": False,
            "reason": "state_audit_expected_mismatch",
            "state_last_sent_at_utc": state_at,
            "audit_last_sent_at_utc": audit_at,
        }
    migrated = dict(state)
    migrated.update(
        {
            "schema_version": 2,
            "record_type": "sec_outbound_anchor",
            "eligible_for_cooldown": True,
            "recovery_probe_required": bool(state.get("recovery_probe_required", True)),
            "status_code": state.get("status_code", latest.get("status_code")),
            "result": state.get("result", latest.get("result")),
        }
    )
    if not migrated["recovery_probe_required"]:
        return {"ok": False, "reason": "recovery_not_required"}
    _write_json_atomic(state_path, migrated)
    try:
        _secure_sec_artifact(audit_path)
        _secure_sec_artifact(state_path)
    except OSError as exc:
        return {"ok": False, "reason": f"permission_migration_failed:{type(exc).__name__}"}
    decision = sec_cooldown_anchor(root)
    evidence = sec_recovery_file_evidence(root)
    return {
        "ok": True,
        "reason": "anchor_reconciled",
        "last_sent_at_utc": normalized_state.isoformat(),
        "next_eligible_at_utc": decision.get("next_eligible_at_utc"),
        "ready": bool(decision.get("ready")),
        **evidence,
    }


def sec_recovery_artifact_status(ticker: str) -> Dict[str, Any]:
    mapping = _load_cached_company_tickers()
    normalized = _normalize_us_ticker(ticker)
    target = mapping.get(normalized) if mapping else None
    aapl = mapping.get("AAPL") if mapping else None
    cik = str((target or {}).get("cik") or "")
    submissions = {}
    companyfacts = {}
    if cik:
        try:
            submissions = json.loads(_submissions_cache_path(cik).read_text(encoding="utf-8"))
        except (OSError, json.JSONDecodeError, TypeError):
            submissions = {}
        companyfacts = _load_cached_companyfacts(_companyfacts_cache_path(cik), cik)
    return {
        "ticker_map_entries": len(mapping),
        "ticker_map_valid": _is_ticker_map_valid(mapping),
        "aapl_cik_present": bool(aapl and aapl.get("cik")),
        "target": normalized,
        "target_cik_present": bool(cik),
        "submissions_valid": isinstance(submissions.get("filings"), dict),
        "companyfacts_valid": bool(companyfacts),
    }


def get_official_note_sections(
    ticker: str,
    curr_date: Optional[str] = None,
    max_sections: int = 12,
    max_paragraphs: int = 18,
) -> str:
    filing = _find_latest_filing(ticker, ("10-Q", "10-K"), curr_date)
    if not filing:
        return f"<SEC note-section analysis unavailable: no recent 10-Q/10-K filing found for {ticker}>"
    document_url = _filing_document_url(filing)
    if not document_url:
        return f"<SEC note-section analysis unavailable: could not build filing URL for {ticker}>"
    try:
        filing_html = _request_text(document_url)
    except Exception as exc:
        logger.warning("SEC filing note download failed for %s: %s", ticker, exc)
        return f"<SEC note-section analysis unavailable: {type(exc).__name__}>"

    sections = _extract_note_sections(_ordered_blocks_from_html(filing_html))
    if not sections:
        return f"<SEC note-section analysis unavailable: no note-like sections detected in the latest filing for {ticker}>"

    scored_rows: List[tuple[int, str, str]] = []
    for heading, paragraphs in sections.items():
        for paragraph in paragraphs:
            scored_rows.append((_score_paragraph(paragraph, heading), heading, paragraph))
    scored_rows.sort(key=lambda item: (item[0], len(item[2])), reverse=True)

    lines = [
        f"## Dedicated SEC 10-Q / 10-K note-section analysis for {ticker}",
        f"- Form: {filing.get('form') or '?'}",
        f"- Filing date: {filing.get('filingDate') or '?'}",
        f"- Accession no: {filing.get('accessionNumber') or '?'}",
        f"- Source: {document_url}",
        f"- Note sections identified: {len(sections)}",
        f"- Note paragraphs collected: {sum(len(value) for value in sections.values())}",
        "",
        "### Identified note headings",
    ]
    for heading in list(sections.keys())[:max_sections]:
        lines.append(f"- {heading}")
    lines.append("")
    lines.append("### Prioritized note paragraphs")
    for score, heading, paragraph in scored_rows[:max_paragraphs]:
        lines.append(f"- [score={score}] {heading}: {paragraph}")
    lines.append("")
    lines.append("### Section coverage map")
    for heading in list(sections.keys())[:max_sections]:
        lines.append(f"#### {heading}")
        for paragraph in sections[heading][:2]:
            lines.append(f"- {paragraph}")
        lines.append("")
    return "\n".join(lines).strip()


def get_financial_statement_details_sec(
    ticker: str,
    curr_date: Optional[str] = None,
    max_lines_per_section: int = 12,
) -> str:
    company_meta = _resolve_company_meta(ticker)
    if not company_meta:
        return f"<SEC XBRL financial statements unavailable: no company mapping found for {ticker}>"
    filing = _find_latest_filing(ticker, ("10-Q", "10-K"), curr_date)
    if not filing:
        return f"<SEC XBRL financial statements unavailable: no recent 10-Q/10-K filing found for {ticker}>"

    companyfacts_url = _SEC_COMPANYFACTS_URL.format(cik=company_meta["cik"])
    try:
        companyfacts_payload = _request_companyfacts(company_meta["cik"])
    except Exception as exc:
        logger.warning("SEC companyfacts download failed for %s: %s", ticker, exc)
        return f"<SEC XBRL financial statements unavailable: {type(exc).__name__}>"

    section_lines: Dict[str, List[str]] = {}
    matched_count = 0
    for section_name, items in _SEC_STATEMENT_LINE_ITEMS.items():
        rendered_rows: List[str] = []
        for label, concept_names in items:
            rows = _companyfacts_rows(companyfacts_payload, concept_names)
            current_row = _select_filing_fact_row(rows, filing, curr_date)
            if not current_row:
                continue
            previous_row = _select_previous_fact_row(rows, current_row)
            matched_count += 1
            current_value = _format_fact_value(current_row.get("val"), str(current_row.get("_unit") or ""))
            current_end = current_row.get("end") or "?"
            concept_name = f"{current_row.get('_taxonomy')}:{current_row.get('_concept')}"
            line = f"- {label} = {current_value} (concept: {concept_name}, period end: {current_end}"
            if previous_row:
                previous_value = _format_fact_value(previous_row.get("val"), str(previous_row.get("_unit") or ""))
                previous_end = previous_row.get("end") or "?"
                line += f", prev: {previous_value} @ {previous_end}"
            line += ")"
            rendered_rows.append(line)
        if rendered_rows:
            section_lines[section_name] = rendered_rows[:max_lines_per_section]

    if not section_lines:
        return f"<SEC XBRL financial statements unavailable: no matched statement concepts found for {ticker}>"

    lines = [
        f"## Official SEC XBRL detailed financial statements for {ticker}",
        f"- Company: {company_meta.get('title') or ticker}",
        f"- Filing form: {filing.get('form') or '?'}",
        f"- Filing date: {filing.get('filingDate') or '?'}",
        f"- Accession no: {filing.get('accessionNumber') or '?'}",
        f"- Source: {companyfacts_url}",
        f"- Matched line items: {matched_count}",
        "",
    ]
    for section_name, rendered_rows in section_lines.items():
        lines.append(f"### {section_name}")
        lines.extend(rendered_rows)
        lines.append("")
    return "\n".join(lines).strip()
