"""소스별 파싱 — ECOS 응답과 yfinance 일봉을 (날짜, 값) 시퀀스로 정규화한다."""

from __future__ import annotations

import logging
import traceback

import pandas as pd
import pytest
import requests

from service.providers.adapters import kr_macro_linkage
from service.providers.adapters.kr_policy import BOK_ECOS_API_KEY_ENV

_history_close_points = kr_macro_linkage._history_close_points
_parse_ecos_rows = kr_macro_linkage._parse_ecos_rows
fetch_kr_rates_daily = kr_macro_linkage.fetch_kr_rates_daily

_FAKE_ECOS_KEY = "ecos-test-key-must-not-leak"


def _ecos_request_error(kind: str) -> requests.RequestException:
    url = (
        "https://ecos.bok.or.kr/api/StatisticSearch/"
        f"{_FAKE_ECOS_KEY}/json/kr/1/10/731Y001/D/20260701/20260727/0000001"
    )
    if kind == "connection":
        return requests.ConnectionError(f"connection failed for {url}")
    response = requests.Response()
    response.status_code = 500
    response.url = url
    response.request = requests.Request("GET", url).prepare()
    try:
        response.raise_for_status()
    except requests.RequestException as exc:
        return exc
    raise AssertionError("expected HTTP failure")


def _capture_failure(call):
    try:
        call()
    except Exception as exc:  # noqa: BLE001 - 보안 회귀에서 최종 노출 문자열을 검사한다.
        return exc, traceback.format_exc()
    raise AssertionError("expected request failure")


def _ecos_payload(rows: list[dict]) -> dict:
    return {"StatisticSearch": {"list_total_count": len(rows), "row": rows}}


def test_ecos_rows_are_normalized_and_clipped():
    payload = _ecos_payload(
        [
            {"TIME": "20260724", "DATA_VALUE": "1390.5"},
            {"TIME": "20260727", "DATA_VALUE": "1392.0"},
            {"TIME": "20260728", "DATA_VALUE": "9999.0"},
            {"TIME": "2026-07", "DATA_VALUE": "1.0"},
            {"TIME": "20260723", "DATA_VALUE": None},
        ]
    )

    points, error = _parse_ecos_rows(payload, analysis_date="2026-07-27")

    assert error == ""
    assert points == [("2026-07-24", 1390.5), ("2026-07-27", 1392.0)]


def test_ecos_result_error_is_surfaced():
    points, error = _parse_ecos_rows(
        {"RESULT": {"CODE": "INFO-200", "MESSAGE": "해당하는 데이터가 없습니다."}},
        analysis_date="2026-07-27",
    )

    assert points == []
    assert error.startswith("INFO-200")


def test_missing_ecos_key_degrades_without_network(monkeypatch):
    monkeypatch.delenv(BOK_ECOS_API_KEY_ENV, raising=False)

    bundle = fetch_kr_rates_daily(analysis_date="2026-07-27", start_date="2025-07-27")

    assert bundle.daily == {}
    assert all(BOK_ECOS_API_KEY_ENV in reason for reason in bundle.missing)


@pytest.mark.parametrize("failure_kind", ["http", "connection"])
def test_ecos_request_failures_never_expose_api_key(monkeypatch, caplog, failure_kind):
    def fail_fetch_json(*_args, **_kwargs):
        raise _ecos_request_error(failure_kind)

    url = (
        "https://ecos.bok.or.kr/api/StatisticSearch/"
        f"{_FAKE_ECOS_KEY}/json/kr/1/10/731Y001/D/20260701/20260727/0000001"
    )
    monkeypatch.setenv(BOK_ECOS_API_KEY_ENV, _FAKE_ECOS_KEY)
    monkeypatch.setattr(kr_macro_linkage, "fetch_json", fail_fetch_json)
    caplog.set_level(logging.WARNING, logger=kr_macro_linkage.__name__)

    exc, rendered_traceback = _capture_failure(
        lambda: kr_macro_linkage._request_ecos_payload(
            url,
            series_name="USDKRW",
            timeout_seconds=1,
        )
    )
    bundle = fetch_kr_rates_daily(
        analysis_date="2026-07-27",
        start_date="2026-07-01",
        timeout_seconds=1,
    )

    exposed_surfaces = "\n".join(
        (str(exc), rendered_traceback, repr(bundle.missing), caplog.text)
    )
    assert _FAKE_ECOS_KEY not in exposed_surfaces
    assert isinstance(exc, kr_macro_linkage.EcosRequestError)
    assert bundle.daily == {}


def test_history_close_points_normalize_timezone_and_clip():
    index = pd.to_datetime(
        ["2026-07-24 09:00", "2026-07-27 09:00", "2026-07-28 09:00"]
    ).tz_localize("Asia/Seoul")
    history = pd.DataFrame({"Close": [3100.0, 3125.5, 9999.0], "Open": [1.0, 2.0, 3.0]}, index=index)

    points = _history_close_points(history, analysis_date="2026-07-27")

    assert points == [("2026-07-24", 3100.0), ("2026-07-27", 3125.5)]


def test_history_close_points_tolerate_empty_frames():
    assert _history_close_points(pd.DataFrame(), analysis_date="2026-07-27") == []
    assert _history_close_points(None, analysis_date="2026-07-27") == []
