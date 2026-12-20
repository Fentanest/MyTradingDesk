"""FRED macro vendor: alias resolution, configuration errors, output formatting,
missing-value handling, lookahead-safe windowing, and router integration.

All API access is mocked, so these run without a network connection or a key.
"""
import copy
import json
import logging
import traceback
import unittest
from unittest import mock

import pytest
import requests

import tradingagents.dataflows.config as config_module
import tradingagents.default_config as default_config
from tradingagents.dataflows import fred, interface
from tradingagents.dataflows.config import set_config

# A small, stable set of observations to format against.
_META = {
    "seriess": [
        {
            "title": "Unemployment Rate",
            "units_short": "%",
            "frequency": "Monthly",
            "seasonal_adjustment_short": "SA",
        }
    ]
}
_OBS = {
    "observations": [
        {"date": "2025-06-01", "value": "4.1"},
        {"date": "2025-07-01", "value": "4.3"},
        {"date": "2025-08-01", "value": "."},   # missing -> skipped
        {"date": "2025-09-01", "value": "4.4"},
    ]
}
_FAKE_FRED_KEY = "fred-test-key-must-not-leak"


def _fred_failure_response(kind: str) -> requests.Response:
    response = requests.Response()
    response.url = (
        "https://api.stlouisfed.org/fred/series"
        f"?series_id=UNRATE&api_key={_FAKE_FRED_KEY}"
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
    except Exception as exc:  # noqa: BLE001 - inspect every user-visible failure surface.
        return exc, traceback.format_exc()
    raise AssertionError("expected request failure")


def _request_stub(meta=_META, obs=_OBS):
    """Build a _request replacement that dispatches on the endpoint path."""
    def _impl(path, params):
        if path == "series":
            return meta
        if path == "series/observations":
            return obs
        raise AssertionError(f"unexpected FRED path: {path}")
    return _impl


@pytest.mark.unit
class FredResolutionTests(unittest.TestCase):
    def test_alias_maps_to_series_id(self):
        self.assertEqual(fred._resolve_series_id("cpi"), "CPIAUCSL")
        self.assertEqual(fred._resolve_series_id("unemployment"), "UNRATE")

    def test_alias_is_case_and_separator_insensitive(self):
        self.assertEqual(fred._resolve_series_id("Fed Funds Rate"), "FEDFUNDS")
        self.assertEqual(fred._resolve_series_id("10y-treasury"), "DGS10")

    def test_euro_area_aliases_map_to_series_ids(self):
        expected = {
            "ecb_deposit_rate": "ECBDFR",
            "ecb_main_refi_rate": "ECBMRRFR",
            "euro_hicp": "CP0000EZ19M086NEST",
            "euro_core_hicp": "00XEFDEZ19M086NEST",
            "euro_real_gdp": "CLVMNACSCAB1GQEA19",
            "germany_10y": "IRLTLT01DEM156N",
            "france_10y": "IRLTLT01FRM156N",
            "eur_usd": "DEXUSEU",
        }
        for alias, series_id in expected.items():
            with self.subTest(alias=alias):
                self.assertEqual(fred._resolve_series_id(alias), series_id)
        self.assertEqual(fred._resolve_series_id("ECB Deposit Rate"), "ECBDFR")
        self.assertEqual(fred._resolve_series_id("euro-hicp"), "CP0000EZ19M086NEST")

    def test_unknown_alias_is_treated_as_raw_series_id(self):
        # Power users can pass any FRED series ID; we uppercase by convention.
        self.assertEqual(fred._resolve_series_id("dgs30"), "DGS30")
        self.assertEqual(fred._resolve_series_id("MyCustomSeries"), "MYCUSTOMSERIES")

    def test_descriptive_phrase_is_rejected(self):
        # An LLM phrase (spaces / too long) is not a series ID — reject up front
        # with guidance rather than 400ing the API.
        for bad in ("bank of japan rate", "the unemployment number", "X" * 31):
            with self.assertRaises(ValueError):
                fred._resolve_series_id(bad)

    def test_get_macro_data_returns_guidance_on_bad_indicator(self):
        # Invalid indicator -> actionable message, not a crash (no API call).
        out = fred.get_macro_data("bank of japan rate", "2026-01-01")
        self.assertIn("FRED", out)
        self.assertIn("not a known macro alias", out)


@pytest.mark.unit
class FredConfigTests(unittest.TestCase):
    def test_missing_key_raises_not_configured(self):
        with mock.patch.dict("os.environ", {}, clear=True), \
                self.assertRaises(fred.FredNotConfiguredError):
            fred.get_api_key()

    def test_not_configured_is_a_value_error(self):
        # Routing relies on this subclassing for "vendor unavailable" handling.
        self.assertTrue(issubclass(fred.FredNotConfiguredError, ValueError))


@pytest.mark.unit
class FredFormattingTests(unittest.TestCase):
    def test_report_has_header_latest_change_and_table(self):
        with mock.patch.object(fred, "_request", side_effect=_request_stub()):
            out = fred.get_macro_data("unemployment", "2025-09-30", 365)
        self.assertIn("## FRED: Unemployment Rate (UNRATE)", out)
        self.assertIn("Units: %", out)
        self.assertIn("Frequency: Monthly (SA)", out)
        self.assertIn("**Latest:** 4.4 (2025-09-01)", out)
        # The change names the observations it spans, not the lookback window.
        self.assertIn("**Change from 2025-06-01 to 2025-09-01:** +0.30 (+7.32%), from 4.1", out)
        self.assertNotIn("Change over window", out)
        self.assertIn("| 2025-06-01 | 4.1 |", out)

    def test_missing_value_is_skipped(self):
        with mock.patch.object(fred, "_request", side_effect=_request_stub()):
            out = fred.get_macro_data("unemployment", "2025-09-30", 365)
        # the "." observation must not appear as a row
        self.assertNotIn("2025-08-01", out)

    def test_empty_window_reports_no_observations(self):
        empty = {"observations": []}
        with mock.patch.object(fred, "_request", side_effect=_request_stub(obs=empty)):
            out = fred.get_macro_data("unemployment", "2025-09-30", 30)
        self.assertIn("No observations", out)

    def test_unknown_series_returns_not_found_message(self):
        # A well-formed but unknown series ID returns guidance, not a crash, so
        # the run is not aborted over an optional macro lookup.
        no_series = {"seriess": []}
        with mock.patch.object(fred, "_request", side_effect=_request_stub(meta=no_series)):
            out = fred.get_macro_data("totally_unknown_xyz", "2025-09-30", 30)
        self.assertIn("not found", out)

    def test_long_series_is_truncated_but_change_uses_full_range(self):
        # Build > MAX_ROWS observations deterministically.
        obs = {
            "observations": [
                {"date": f"2025-01-{(i % 28) + 1:02d}", "value": str(i)}
                for i in range(fred.MAX_ROWS + 10)
            ]
        }
        with mock.patch.object(fred, "_request", side_effect=_request_stub(obs=obs)):
            out = fred.get_macro_data("unemployment", "2025-12-31", 365)
        self.assertIn(f"most recent {fred.MAX_ROWS}", out)
        self.assertIn("+49.00, from 0\n", out)
        body_rows = [ln for ln in out.splitlines() if ln.startswith("| 2025")]
        self.assertEqual(len(body_rows), fred.MAX_ROWS)

    def test_window_is_lookahead_safe(self):
        # observation_end must equal curr_date so a past date never pulls future data.
        captured = {}

        def _capture(path, params):
            captured[path] = params
            return _META if path == "series" else _OBS

        with mock.patch.object(fred, "_request", side_effect=_capture):
            fred.get_macro_data("unemployment", "2025-09-30", 90)
        obs_params = captured["series/observations"]
        self.assertEqual(obs_params["observation_end"], "2025-09-30")
        self.assertEqual(obs_params["observation_start"], "2025-07-02")  # 90d back

    def test_requests_pin_the_data_vintage(self):
        # #1275: both the metadata and observations requests must pin the vintage
        # to curr_date (clamped to FRED's today), or FRED serves the latest
        # revision and revision-prone series leak future information. A past
        # curr_date sits below FRED's today, so it pins through unchanged.
        captured = {}

        def _capture(path, params):
            captured[path] = params
            return _META if path == "series" else _OBS

        with mock.patch.object(fred, "_fred_today", return_value="2026-01-01"), \
                mock.patch.object(fred, "_request", side_effect=_capture):
            fred.get_macro_data("cpi", "2025-09-30", 90)

        for path in ("series", "series/observations"):
            self.assertEqual(captured[path]["realtime_start"], "2025-09-30", path)
            self.assertEqual(captured[path]["realtime_end"], "2025-09-30", path)

    def test_future_curr_date_clamps_vintage_to_fred_today(self):
        # #1275 regression: on a live run curr_date is the caller's LOCAL date,
        # which can be a day ahead of FRED's US-Central clock. Pinning the vintage
        # to that future date 400s, and the routing layer then drops macro data
        # silently. The pin must clamp to FRED's today; the observation window
        # (future bars can't exist yet) stays at curr_date.
        captured = {}

        def _capture(path, params):
            captured[path] = params
            return _META if path == "series" else _OBS

        with mock.patch.object(fred, "_fred_today", return_value="2026-08-31"), \
                mock.patch.object(fred, "_request", side_effect=_capture):
            fred.get_macro_data("cpi", "2026-09-01", 90)  # local a day ahead of Chicago

        for path in ("series", "series/observations"):
            self.assertEqual(captured[path]["realtime_start"], "2026-08-31", path)
            self.assertEqual(captured[path]["realtime_end"], "2026-08-31", path)
        # the observation window still tracks curr_date, not the clamped vintage
        self.assertEqual(captured["series/observations"]["observation_end"], "2026-09-01")


@pytest.mark.unit
class FredRoutingTests(unittest.TestCase):
    def setUp(self):
        config_module._config = copy.deepcopy(default_config.DEFAULT_CONFIG)

    def tearDown(self):
        config_module._config = copy.deepcopy(default_config.DEFAULT_CONFIG)

    def test_macro_category_routes_to_fred(self):
        self.assertEqual(
            interface.get_category_for_method("get_macro_indicators"), "macro_data"
        )
        set_config({"data_vendors": {"macro_data": "fred"}})
        with mock.patch.dict(
            interface.VENDOR_METHODS,
            {"get_macro_indicators": {"fred": lambda *a, **k: "MACRO_OK"}},
            clear=False,
        ):
            out = interface.route_to_vendor("get_macro_indicators", "cpi", "2026-06-01", 365)
        self.assertEqual(out, "MACRO_OK")

    def test_not_configured_degrades_gracefully(self):
        # macro_data is optional: with only fred and no key, the router degrades
        # to a sentinel instead of aborting the run — a missing optional key must
        # not crash an analysis.
        set_config({"data_vendors": {"macro_data": "fred"}})

        def _unconfigured(*a, **k):
            raise fred.FredNotConfiguredError("FRED_API_KEY not set")

        with mock.patch.dict(
            interface.VENDOR_METHODS,
            {"get_macro_indicators": {"fred": _unconfigured}},
            clear=False,
        ):
            out = interface.route_to_vendor("get_macro_indicators", "cpi", "2026-06-01", 365)
        self.assertIn("DATA_UNAVAILABLE", out)


@pytest.mark.unit
@pytest.mark.parametrize("failure_kind", ["http", "connection", "application"])
def test_fred_request_failures_never_expose_api_key(
    monkeypatch,
    caplog,
    failure_kind,
):
    def fake_get(*_args, **_kwargs):
        if failure_kind == "connection":
            raise requests.ConnectionError(
                "connection failed for https://api.stlouisfed.org/fred/series"
                f"?api_key={_FAKE_FRED_KEY}"
            )
        return _fred_failure_response(failure_kind)

    monkeypatch.setattr(
        config_module,
        "_config",
        copy.deepcopy(default_config.DEFAULT_CONFIG),
    )
    set_config({"data_vendors": {"macro_data": "fred"}})
    monkeypatch.setenv("FRED_API_KEY", _FAKE_FRED_KEY)
    monkeypatch.setattr(fred.requests, "get", fake_get)
    caplog.set_level(logging.WARNING, logger=interface.__name__)

    exc, rendered_traceback = _capture_failure(
        lambda: fred._request("series", {"series_id": "UNRATE"})
    )
    rendered = interface.route_to_vendor(
        "get_macro_indicators",
        "unemployment",
        "2026-06-01",
        365,
    )

    exposed_surfaces = "\n".join(
        (str(exc), rendered_traceback, rendered, caplog.text)
    )
    assert _FAKE_FRED_KEY not in exposed_surfaces
    assert "DATA_UNAVAILABLE" in rendered
    if failure_kind == "application":
        assert "[REDACTED]" in str(exc)
    else:
        assert isinstance(exc, fred.FredRequestError)


if __name__ == "__main__":
    unittest.main()


_KEY = "abcdef0123456789abcdef0123456789"


@pytest.mark.unit
class TestKeyKeptOutOfErrors:
    """The key travels as a query parameter, and requests quotes the full URL in
    its error messages, so any log or traceback would carry it (#1324). This
    fork raises its own FredRequestError with the key and the chain dropped."""

    def _raises(self, **patch):
        with mock.patch.dict("os.environ", {"FRED_API_KEY": _KEY}), \
             mock.patch("tradingagents.dataflows.fred.requests.get", **patch), \
             pytest.raises(fred.FredRequestError) as caught:
            fred._request("series", {"series_id": "DGS10"})
        return caught.value

    def test_http_error_message_carries_no_key(self):
        response = mock.Mock(status_code=502)
        response.raise_for_status.side_effect = requests.HTTPError(
            f"502 Server Error for url: https://api.stlouisfed.org/fred/series?api_key={_KEY}",
            response=response,
        )
        exc = self._raises(return_value=response)
        assert _KEY not in str(exc) and _KEY not in repr(exc)
        assert exc.__cause__ is None and exc.__context__ is None  # no chain holds the key

    def test_connection_error_before_any_response_carries_no_key(self):
        exc = self._raises(side_effect=requests.ConnectionError(
            f"Max retries exceeded with url: /fred/series?series_id=DGS10&api_key={_KEY}"))
        assert _KEY not in str(exc) and exc.__context__ is None


@pytest.mark.unit
def test_error_without_the_key_in_its_message_still_drops_the_request():
    # Some timeout messages omit the URL, but the attached request still has it;
    # the raised error must hold neither the request nor the original exception.
    import requests as rq
    req = rq.Request("GET", f"https://api.stlouisfed.org/fred/series?api_key={_KEY}").prepare()
    with mock.patch.dict("os.environ", {"FRED_API_KEY": _KEY}), \
         mock.patch("tradingagents.dataflows.fred.requests.get", side_effect=rq.Timeout("Read timed out.", request=req)), \
         pytest.raises(fred.FredRequestError) as caught:
        fred._request("series", {"series_id": "DGS10"})
    assert caught.value.__context__ is None and _KEY not in repr(caught.value)
