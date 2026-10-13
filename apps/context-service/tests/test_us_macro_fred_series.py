"""FRED 계산용 시계열 페처 — 파싱/룩어헤드/degrade 경로."""

from __future__ import annotations

import json
import logging
import traceback

import pytest
import requests

from service.providers.adapters import us_macro_fred

from us_macro_fred_test_support import (
    clear_api_key,
    observation,
    patch_observations,
    patch_observations_raising,
    use_api_key,
)


_FAKE_FRED_KEY = "fred-test-key-must-not-leak"


def _fred_failure_response(kind: str) -> requests.Response:
    response = requests.Response()
    response.url = (
        "https://api.stlouisfed.org/fred/series/observations"
        f"?series_id=VIXCLS&api_key={_FAKE_FRED_KEY}"
    )
    response.request = requests.Request("GET", response.url).prepare()
    if kind == "application":
        response.status_code = 400
        response._content = json.dumps(
            {"error_message": f"invalid api_key {_FAKE_FRED_KEY}"}
        ).encode()
    else:
        response.status_code = 500
        response._content = b"upstream failed"
    return response


def _capture_failure(call):
    try:
        call()
    except Exception as exc:  # noqa: BLE001 - 보안 회귀에서 최종 노출 문자열을 검사한다.
        return exc, traceback.format_exc()
    raise AssertionError("expected request failure")


def test_alias_and_raw_series_ids_resolve():
    assert us_macro_fred.resolve_series_id("10y_treasury") == "DGS10"
    assert us_macro_fred.resolve_series_id("dollar index") == "DTWEXBGS"
    assert us_macro_fred.resolve_series_id("CPIAUCSL") == "CPIAUCSL"
    with pytest.raises(ValueError):
        us_macro_fred.resolve_series_id("bank of japan policy rate")


def test_points_are_parsed_sorted_and_missing_values_dropped(monkeypatch):
    use_api_key(monkeypatch)
    calls: list[dict] = []
    patch_observations(
        monkeypatch,
        [
            observation("2026-07-20", "4.10"),
            observation("2026-07-21", "."),
            observation("2026-07-22", "4.25"),
            observation("2026-07-23", ""),
        ],
        calls=calls,
    )

    series = us_macro_fred.fetch_fred_series(
        "10y_treasury",
        observation_start="2026-07-01",
        observation_end="2026-07-27",
    )

    assert series.ok
    assert series.series_id == "DGS10"
    assert series.points == (("2026-07-20", 4.10), ("2026-07-22", 4.25))
    assert calls[0]["observation_end"] == "2026-07-27"


def test_observations_after_the_end_date_are_dropped(monkeypatch):
    use_api_key(monkeypatch)
    patch_observations(
        monkeypatch,
        [observation("2026-07-27", "4.20"), observation("2026-07-28", "9.99")],
    )

    series = us_macro_fred.fetch_fred_series(
        "10y_treasury",
        observation_start="2026-07-01",
        observation_end="2026-07-27",
    )

    assert series.points == (("2026-07-27", 4.20),)


def test_missing_api_key_degrades_without_raising(monkeypatch):
    clear_api_key(monkeypatch)

    series = us_macro_fred.fetch_fred_series(
        "vix",
        observation_start="2026-07-01",
        observation_end="2026-07-27",
    )

    assert not series.ok
    assert series.error == f"{us_macro_fred.FRED_API_KEY_ENV} not set"


def test_network_failure_degrades_without_raising(monkeypatch):
    use_api_key(monkeypatch)
    patch_observations_raising(monkeypatch, TimeoutError("slow"))

    series = us_macro_fred.fetch_fred_series(
        "vix",
        observation_start="2026-07-01",
        observation_end="2026-07-27",
    )

    assert not series.ok
    assert series.error == "TimeoutError"


@pytest.mark.parametrize("failure_kind", ["http", "connection", "application"])
def test_request_failures_never_expose_api_key(monkeypatch, caplog, failure_kind):
    def fake_get(*_args, **_kwargs):
        if failure_kind == "connection":
            raise requests.ConnectionError(
                "connection failed for "
                f"https://api.stlouisfed.org/fred/series?api_key={_FAKE_FRED_KEY}"
            )
        return _fred_failure_response(failure_kind)

    monkeypatch.setattr(us_macro_fred.requests, "get", fake_get)
    caplog.set_level(logging.WARNING, logger=us_macro_fred.__name__)

    def request_once():
        return us_macro_fred.request_observations(
            "VIXCLS",
            observation_start="2026-07-01",
            observation_end="2026-07-27",
            api_key=_FAKE_FRED_KEY,
        )

    exc, rendered_traceback = _capture_failure(request_once)
    series = us_macro_fred.fetch_fred_series(
        "vix",
        observation_start="2026-07-01",
        observation_end="2026-07-27",
        api_key=_FAKE_FRED_KEY,
    )

    exposed_surfaces = "\n".join(
        (str(exc), rendered_traceback, str(series.error), caplog.text)
    )
    assert _FAKE_FRED_KEY not in exposed_surfaces
    assert not series.ok
    if failure_kind == "application":
        assert "[REDACTED]" in str(exc)
    else:
        assert isinstance(exc, us_macro_fred.FredRequestError)


def test_empty_window_is_reported_as_error(monkeypatch):
    use_api_key(monkeypatch)
    patch_observations(monkeypatch, [])

    series = us_macro_fred.fetch_fred_series(
        "cpi",
        observation_start="2026-07-01",
        observation_end="2026-07-27",
    )

    assert series.error == "no observations in window"


def test_series_map_fetches_every_alias(monkeypatch):
    use_api_key(monkeypatch)
    calls: list[dict] = []
    patch_observations(monkeypatch, [observation("2026-07-27", "1.0")], calls=calls)

    result = us_macro_fred.fetch_fred_series_map(
        ["10y_treasury", "vix", "dollar_index"],
        observation_start="2026-07-01",
        observation_end="2026-07-27",
    )

    assert set(result) == {"10y_treasury", "vix", "dollar_index"}
    assert all(series.ok for series in result.values())
    assert sorted(call["series_id"] for call in calls) == ["DGS10", "DTWEXBGS", "VIXCLS"]


def test_series_map_without_key_skips_the_network(monkeypatch):
    clear_api_key(monkeypatch)
    patch_observations_raising(monkeypatch, AssertionError("network must not be touched"))

    result = us_macro_fred.fetch_fred_series_map(
        ["10y_treasury", "vix"],
        observation_start="2026-07-01",
        observation_end="2026-07-27",
    )

    assert [series.series_id for series in result.values()] == ["DGS10", "VIXCLS"]
    assert all(series.error == f"{us_macro_fred.FRED_API_KEY_ENV} not set" for series in result.values())
