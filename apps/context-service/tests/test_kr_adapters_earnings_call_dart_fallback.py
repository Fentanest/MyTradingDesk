from __future__ import annotations

import inspect
import json
import logging
import traceback

import pytest
import requests

from kr_earnings_call_dart_fallback_test_support import render_earnings_call_dart_fallback
from service.providers.adapters import kr_official


_FAKE_DART_KEY = "dart-test-key-must-not-leak"


def _dart_failure_response(kind: str) -> requests.Response:
    response = requests.Response()
    response.url = (
        "https://opendart.fss.or.kr/api/company.json"
        f"?crtfc_key={_FAKE_DART_KEY}&corp_code=00126380"
    )
    response.request = requests.Request("GET", response.url).prepare()
    response.status_code = 200 if kind == "application" else 500
    response._content = (
        json.dumps(
            {
                "status": "999",
                "message": f"invalid crtfc_key {_FAKE_DART_KEY}",
            }
        ).encode()
        if kind == "application"
        else b"upstream failed"
    )
    return response


def _capture_failure(call):
    try:
        call()
    except Exception as exc:  # noqa: BLE001 - 보안 회귀에서 최종 노출 문자열을 검사한다.
        return exc, traceback.format_exc()
    raise AssertionError("expected request failure")


def test_get_earnings_call_transcript_uses_dart_fallback(monkeypatch):
    rendered = render_earnings_call_dart_fallback(monkeypatch)

    assert "standardized public Korea earnings-call transcript feed is not configured" in rendered
    assert "DART 본문" in rendered


def test_opendart_all_http_calls_use_sanitizing_boundary():
    module_source = inspect.getsource(kr_official)
    boundary_source = inspect.getsource(kr_official._request_response)

    assert module_source.count("requests.get(") == 1
    assert "requests.get(" in boundary_source


@pytest.mark.parametrize("failure_kind", ["http", "connection", "application"])
def test_opendart_request_failures_never_expose_api_key(monkeypatch, caplog, failure_kind):
    def fake_get(*_args, **_kwargs):
        if failure_kind == "connection":
            raise requests.ConnectionError(
                "connection failed for https://opendart.fss.or.kr/api/company.json"
                f"?crtfc_key={_FAKE_DART_KEY}"
            )
        return _dart_failure_response(failure_kind)

    monkeypatch.setenv("OPENDART_API_KEY", _FAKE_DART_KEY)
    monkeypatch.setattr(kr_official.requests, "get", fake_get)
    monkeypatch.setattr(
        kr_official,
        "_resolve_corp_meta",
        lambda _ticker: {"corp_code": "00126380"},
    )
    caplog.set_level(logging.WARNING, logger=kr_official.__name__)

    params = {"crtfc_key": _FAKE_DART_KEY, "corp_code": "00126380"}
    exc, rendered_traceback = _capture_failure(
        lambda: kr_official._request_json("company.json", params)
    )
    rendered = kr_official.get_company_overview_dart("005930.KS")

    exposed_surfaces = "\n".join(
        (str(exc), rendered_traceback, rendered, caplog.text)
    )
    assert _FAKE_DART_KEY not in exposed_surfaces
    assert "unavailable" in rendered
    if failure_kind == "application":
        assert "[REDACTED]" in str(exc)
    else:
        assert isinstance(exc, kr_official.OpenDartRequestError)
