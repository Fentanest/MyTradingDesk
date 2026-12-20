"""The vendor data-error hierarchy: every "vendor couldn't return usable data"
condition derives from VendorError, so the router catches base types and any
vendor slots in without new handling.
"""
import copy
import inspect
import json
import logging
import traceback
import unittest
from unittest import mock

import pytest
import requests

import tradingagents.dataflows.config as config_module
import tradingagents.default_config as default_config
from tradingagents.dataflows import interface, opendart
from tradingagents.dataflows.alpha_vantage_common import (
    AlphaVantageNotConfiguredError,
    AlphaVantageRateLimitError,
)
from tradingagents.dataflows.config import set_config
from tradingagents.dataflows.errors import (
    NoMarketDataError,
    VendorError,
    VendorNotConfiguredError,
    VendorRateLimitError,
    VendorUnavailableError,
)
from tradingagents.dataflows.fred import FredNotConfiguredError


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
    except Exception as exc:  # noqa: BLE001 - inspect every user-visible failure surface.
        return exc, traceback.format_exc()
    raise AssertionError("expected request failure")


@pytest.mark.unit
class HierarchyTests(unittest.TestCase):
    def test_all_conditions_derive_from_vendor_error(self):
        for cls in (NoMarketDataError, VendorUnavailableError, VendorRateLimitError, VendorNotConfiguredError):
            self.assertTrue(issubclass(cls, VendorError))
        self.assertTrue(issubclass(VendorRateLimitError, VendorUnavailableError))

    def test_not_configured_is_still_a_value_error(self):
        # Back-compat: existing `except ValueError` callers keep working.
        self.assertTrue(issubclass(VendorNotConfiguredError, ValueError))

    def test_vendor_named_errors_subclass_the_generic_bases(self):
        self.assertTrue(issubclass(AlphaVantageRateLimitError, VendorUnavailableError))
        self.assertTrue(issubclass(AlphaVantageRateLimitError, VendorRateLimitError))
        self.assertTrue(issubclass(AlphaVantageNotConfiguredError, VendorNotConfiguredError))
        self.assertTrue(issubclass(FredNotConfiguredError, VendorNotConfiguredError))
        # ... and therefore still ValueErrors
        self.assertTrue(issubclass(FredNotConfiguredError, ValueError))

    def test_symbol_utils_reexports_no_market_data_error(self):
        from tradingagents.dataflows.symbol_utils import (
            NoMarketDataError as ReExported,
        )
        self.assertIs(ReExported, NoMarketDataError)


@pytest.mark.unit
class RouterHandlesBaseTypesTests(unittest.TestCase):
    def setUp(self):
        config_module._config = copy.deepcopy(default_config.DEFAULT_CONFIG)

    def tearDown(self):
        config_module._config = copy.deepcopy(default_config.DEFAULT_CONFIG)

    def test_rate_limit_subclass_caught_by_base(self):
        # A vendor-named rate-limit error skips to the next vendor in the chain.
        set_config({"data_vendors": {"core_stock_apis": "alpha_vantage,yfinance"}})

        def _throttled(*a, **k):
            raise AlphaVantageRateLimitError("slow down")

        with mock.patch.dict(
            interface.VENDOR_METHODS,
            {"get_stock_data": {"alpha_vantage": _throttled, "yfinance": lambda *a, **k: "YF"}},
            clear=False,
        ):
            out = interface.route_to_vendor("get_stock_data", "AAPL", "2026-01-01", "2026-01-10")
        self.assertEqual(out, "YF")

    def test_not_configured_falls_through_to_next_vendor(self):
        set_config({"data_vendors": {"core_stock_apis": "alpha_vantage,yfinance"}})

        def _unconfigured(*a, **k):
            raise AlphaVantageNotConfiguredError("no key")

        with mock.patch.dict(
            interface.VENDOR_METHODS,
            {"get_stock_data": {"alpha_vantage": _unconfigured, "yfinance": lambda *a, **k: "YF"}},
            clear=False,
        ):
            out = interface.route_to_vendor("get_stock_data", "AAPL", "2026-01-01", "2026-01-10")
        self.assertEqual(out, "YF")

    def test_an_unavailable_vendor_keeps_absence_from_being_claimed(self):
        # The throttled vendor's coverage was never learned, so "no usable data
        # from any configured vendor" would be a claim nobody checked.
        def throttled(*a, **k):
            raise VendorUnavailableError("Yahoo HTTP 429")

        def timed_out(*a, **k):
            raise TimeoutError("read timed out")    # a vendor that does not type its failures

        def not_covered(*a, **k):
            raise NoMarketDataError("AAPL", "AAPL", "not covered")

        for chain in ({"yfinance": throttled, "alpha_vantage": not_covered},
                      {"yfinance": not_covered, "alpha_vantage": throttled},
                      {"alpha_vantage": timed_out, "yfinance": not_covered}):
            set_config({"data_vendors": {"core_stock_apis": ",".join(chain)}})
            with mock.patch.dict(interface.VENDOR_METHODS, {"get_stock_data": chain}, clear=False):
                out = interface.route_to_vendor("get_stock_data", "AAPL", "2026-01-01", "2026-01-10")
            self.assertTrue(out.startswith("DATA_UNAVAILABLE"), out)

    def test_sole_unconfigured_vendor_surfaces_the_error(self):
        # With no fallback, the not-configured condition must surface (not vanish).
        set_config({"data_vendors": {"core_stock_apis": "alpha_vantage"}})

        def _unconfigured(*a, **k):
            raise AlphaVantageNotConfiguredError("no key")

        with mock.patch.dict(
            interface.VENDOR_METHODS,
            {"get_stock_data": {"alpha_vantage": _unconfigured}},
            clear=False,
        ), self.assertRaises(AlphaVantageNotConfiguredError):
            interface.route_to_vendor("get_stock_data", "AAPL", "2026-01-01", "2026-01-10")


@pytest.mark.unit
def test_opendart_all_http_calls_use_sanitizing_boundary():
    module_source = inspect.getsource(opendart)
    boundary_source = inspect.getsource(opendart._request_response)

    assert module_source.count("requests.get(") == 1
    assert "requests.get(" in boundary_source


@pytest.mark.unit
@pytest.mark.parametrize("failure_kind", ["http", "connection", "application"])
def test_opendart_request_failures_never_expose_api_key(
    monkeypatch,
    caplog,
    failure_kind,
):
    def fake_get(*_args, **_kwargs):
        if failure_kind == "connection":
            raise requests.ConnectionError(
                "connection failed for https://opendart.fss.or.kr/api/company.json"
                f"?crtfc_key={_FAKE_DART_KEY}"
            )
        return _dart_failure_response(failure_kind)

    monkeypatch.setenv("OPENDART_API_KEY", _FAKE_DART_KEY)
    monkeypatch.setattr(opendart.requests, "get", fake_get)
    monkeypatch.setattr(
        opendart,
        "_resolve_corp_meta",
        lambda _ticker: {"corp_code": "00126380"},
    )
    caplog.set_level(logging.WARNING, logger=opendart.__name__)

    params = {"crtfc_key": _FAKE_DART_KEY, "corp_code": "00126380"}
    exc, rendered_traceback = _capture_failure(
        lambda: opendart._request_json("company.json", params)
    )
    rendered = opendart.get_company_overview_dart("005930.KS")

    exposed_surfaces = "\n".join(
        (str(exc), rendered_traceback, rendered, caplog.text)
    )
    assert _FAKE_DART_KEY not in exposed_surfaces
    assert "unavailable" in rendered
    if failure_kind == "application":
        assert "[REDACTED]" in str(exc)
    else:
        assert isinstance(exc, opendart.OpenDartRequestError)


if __name__ == "__main__":
    unittest.main()


def test_opendart_report_period_and_lookup_failure_are_not_guessed(monkeypatch):
    for name, code, year in [
        ("분기보고서 (2024.09)", "11014", "2024"),
        ("분기보고서 (2024.03)", "11013", "2024"),
        ("[기재정정]사업보고서 (2025.12)", "11011", "2025"),
    ]:
        assert opendart._report_code_from_name(name) == code
        assert opendart._report_business_year({"report_nm": name, "rcept_dt": "20260310"}) == year

    monkeypatch.setattr(opendart, "_api_key", lambda: "k")
    monkeypatch.setattr(opendart, "_resolve_corp_meta", lambda ticker: {"corp_code": "1"})

    def failing_request(path, params, *, allow_no_data=False):
        raise requests.ConnectionError("down")

    monkeypatch.setattr(opendart, "_request_json", failing_request)
    assert "lookup failed" in opendart.get_financial_statement_details_dart("005930.KS")
    rendered = opendart.get_normalized_insider_activity_dart("005930.KS")
    assert "unavailable" in rendered and "no OpenDART insider" not in rendered
