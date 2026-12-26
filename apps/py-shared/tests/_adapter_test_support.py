"""Shared adapter fixtures for context-service and tradingagents tests.

The two services expose the same adapter contracts (SEC XBRL, OpenDART,
FRED, and KST/market clocks), so their tests share these fixtures instead of
carrying byte-for-byte copies.  Service-specific monkeypatch wiring stays in
each service's test support modules.
"""

from __future__ import annotations

import json
import os
import time
import traceback
from datetime import datetime, timedelta, timezone

import requests

FAKE_DART_KEY = "dart-test-key-must-not-leak"
FAKE_FRED_KEY = "fred-test-key-must-not-leak"
TZ_MATRIX_ZONES = ["UTC", "Asia/Seoul", "America/New_York", "Pacific/Kiritimati"]


# ── SEC XBRL companyfacts fixtures ─────────────────────────────────────────


def _sec_xbrl_fact(value: int) -> dict:
    return {
        "units": {
            "USD": [
                {
                    "accn": "0000320193-26-000001",
                    "form": "10-Q",
                    "filed": "2026-02-01",
                    "fy": 2026,
                    "fp": "Q1",
                    "end": "2025-12-31",
                    "val": value,
                }
            ]
        }
    }


def build_sec_xbrl_balance_facts_payload() -> dict:
    return {"Assets": _sec_xbrl_fact(366800000000)}


def build_sec_xbrl_cashflow_facts_payload() -> dict:
    return {
        "OperatingIncomeLoss": _sec_xbrl_fact(42800000000),
        "NetCashProvidedByUsedInOperatingActivities": _sec_xbrl_fact(38900000000),
    }


def build_sec_xbrl_balance_cashflow_facts_payload(
    *, include_liabilities: bool = False
) -> dict:
    us_gaap = {
        **build_sec_xbrl_balance_facts_payload(),
        **build_sec_xbrl_cashflow_facts_payload(),
    }
    if include_liabilities:
        us_gaap["Liabilities"] = _sec_xbrl_fact(289400000000)
    return {"facts": {"us-gaap": us_gaap}}


def build_sec_xbrl_revenue_facts_payload() -> dict:
    return {
        "facts": {
            "us-gaap": {
                "Revenues": {
                    "units": {
                        "USD": [
                            {
                                "accn": "0000320193-26-000001",
                                "form": "10-Q",
                                "filed": "2026-02-01",
                                "fy": 2026,
                                "fp": "Q1",
                                "end": "2025-12-31",
                                "val": 124300000000,
                            },
                            {
                                "accn": "0000320193-25-000090",
                                "form": "10-Q",
                                "filed": "2025-11-01",
                                "fy": 2025,
                                "fp": "Q4",
                                "end": "2025-09-30",
                                "val": 119600000000,
                            },
                        ]
                    }
                }
            }
        }
    }


def build_sec_xbrl_facts_payload(*, include_liabilities: bool = False) -> dict:
    payload = build_sec_xbrl_revenue_facts_payload()
    payload["facts"]["us-gaap"].update(
        build_sec_xbrl_balance_cashflow_facts_payload(
            include_liabilities=include_liabilities
        )["facts"]["us-gaap"]
    )
    return payload


def assert_sec_xbrl_revenue_history_rendered(rendered: str) -> None:
    assert "Official SEC XBRL detailed financial statements for AAPL" in rendered
    assert "Filing form: 10-Q" in rendered
    assert "Revenue = $124,300,000,000" in rendered
    assert "prev: $119,600,000,000 @ 2025-09-30" in rendered


def assert_sec_xbrl_balance_cashflow_rendered(rendered: str) -> None:
    assert "Operating income = $42,800,000,000" in rendered
    assert "Total assets = $366,800,000,000" in rendered
    assert "Operating cash flow = $38,900,000,000" in rendered


# ── OpenDART / FRED failure fixtures ───────────────────────────────────────


def _dart_failure_response(kind: str) -> requests.Response:
    response = requests.Response()
    response.url = (
        "https://opendart.fss.or.kr/api/company.json"
        f"?crtfc_key={FAKE_DART_KEY}&corp_code=00126380"
    )
    response.request = requests.Request("GET", response.url).prepare()
    response.status_code = 200 if kind == "application" else 500
    response._content = (
        json.dumps(
            {
                "status": "999",
                "message": f"invalid crtfc_key {FAKE_DART_KEY}",
            }
        ).encode()
        if kind == "application"
        else b"upstream failed"
    )
    return response


def _fred_failure_response(
    kind: str,
    *,
    path: str = "series",
    series_id: str = "UNRATE",
) -> requests.Response:
    response = requests.Response()
    response.url = (
        f"https://api.stlouisfed.org/fred/{path}"
        f"?series_id={series_id}&api_key={FAKE_FRED_KEY}"
    )
    response.request = requests.Request("GET", response.url).prepare()
    if kind == "application":
        response.status_code = 400
        response._content = json.dumps(
            {"error_message": f"invalid api_key {FAKE_FRED_KEY}"}
        ).encode()
    else:
        response.status_code = 500
        response._content = b"upstream failed"
    return response


def _capture_failure(call):
    try:
        call()
    except Exception as exc:  # noqa: BLE001 - tests inspect every user-visible surface.
        return exc, traceback.format_exc()
    raise AssertionError("expected request failure")


# ── KST / market clock contract fixtures ───────────────────────────────────


class _TZ:
    """Temporarily change ``TZ`` and apply it with ``time.tzset()``."""

    def __init__(self, name: str) -> None:
        self.name = name
        self._prev: str | None = None

    def __enter__(self) -> None:
        self._prev = os.environ.get("TZ")
        os.environ["TZ"] = self.name
        time.tzset()

    def __exit__(self, *exc: object) -> None:
        if self._prev is None:
            os.environ.pop("TZ", None)
        else:
            os.environ["TZ"] = self._prev
        time.tzset()


def utc_offset_date(hours: int) -> str:
    return (datetime.now(timezone.utc) + timedelta(hours=hours)).date().isoformat()


def naive_datetime_now_hour_marks(zones: list[str] | None = None) -> set[str]:
    """Return naive ``datetime.now()`` hour marks under each zone.

    Used as the discriminator control proving the clock contract assertions
    would fail if production code used naive local time.
    """
    seen = set()
    for zone in zones or TZ_MATRIX_ZONES:
        with _TZ(zone):
            seen.add(datetime.now().strftime("%Y%m%d%H"))  # noqa: DTZ005
    return seen
