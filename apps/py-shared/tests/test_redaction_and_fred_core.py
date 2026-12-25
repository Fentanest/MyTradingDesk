from __future__ import annotations

import pytest
from mtd_shared.fred_core import (
    MACRO_SERIES,
    FredRequestError,
    FredSeries,
    extract_fred_observation_pairs,
    format_fred_macro_report,
    parse_fred_observation_points,
    resolve_series_id,
    safe_series_id,
)
from mtd_shared.redaction import redact_api_key, redact_params_api_key


def test_redact_api_key() -> None:
    assert redact_api_key("failed with key abc123", "abc123") == "failed with key [REDACTED]"
    assert redact_api_key("no secret", "") == "no secret"
    assert redact_api_key(123, "123") == "[REDACTED]"


def test_redact_params_api_key() -> None:
    assert redact_params_api_key("bad key k1", {"crtfc_key": "k1"}) == "bad key [REDACTED]"
    assert redact_params_api_key("bad key", {}) == "bad key"
    assert redact_params_api_key("bad key token", {"crtfc_key": ""}) == "bad key token"
    assert redact_params_api_key(
        "bad key custom",
        {"token": "custom"},
        key_name="token",
    ) == "bad key [REDACTED]"


def test_fred_catalog_resolution_and_type() -> None:
    assert MACRO_SERIES["unemployment"] == "UNRATE"
    assert MACRO_SERIES["euro_hicp"] == "CP0000EZ19M086NEST"
    assert resolve_series_id("Fed Funds Rate") == "FEDFUNDS"
    assert resolve_series_id("10y-treasury") == "DGS10"
    assert resolve_series_id("dgs30") == "DGS30"
    with pytest.raises(ValueError) as short_error:
        resolve_series_id("bank of japan rate")
    assert str(short_error.value) == (
        "'bank of japan rate' is not a known macro alias or a valid FRED series ID"
    )
    with pytest.raises(ValueError) as guided_error:
        resolve_series_id("bank of japan rate", include_guidance=True)
    assert "Use an alias" in str(guided_error.value)
    assert safe_series_id("cpi") == "CPIAUCSL"
    assert safe_series_id("bank of japan rate") == "bank of japan rate"

    assert isinstance(FredRequestError("x"), RuntimeError)
    series = FredSeries(alias="cpi", series_id="CPIAUCSL", points=(("2026-01-01", 1.0),))
    assert series.ok is True
    assert FredSeries(alias="cpi", series_id="CPIAUCSL", error="none").ok is False


def test_fred_observation_point_cleaning() -> None:
    observations = [
        {"date": "2026-07-21", "value": "."},
        {"date": "2026-07-22", "value": "4.25"},
        {"date": "2026-07-20", "value": "4.10"},
        {"date": "2026-07-23", "value": ""},
        {"date": "2026-07-24", "value": "bad"},
        {"date": "", "value": "1.0"},
        {"date": "2026-07-28", "value": "9.99"},
    ]
    assert parse_fred_observation_points(observations, observation_end="2026-07-27") == [
        ("2026-07-20", 4.10),
        ("2026-07-22", 4.25),
    ]
    assert extract_fred_observation_pairs(
        [
            {"date": "2025-06-01", "value": "4.1"},
            {"date": "2025-07-01", "value": "."},
        ]
    ) == [("2025-06-01", "4.1")]


def test_format_fred_macro_report() -> None:
    rendered = format_fred_macro_report(
        series_id="UNRATE",
        title="Unemployment Rate",
        units="%",
        frequency="Monthly",
        seasonal="SA",
        start_date="2025-07-02",
        curr_date="2025-09-30",
        pit="2025-09-30",
        observations=[
            {"date": "2025-06-01", "value": "4.1"},
            {"date": "2025-08-01", "value": "."},
            {"date": "2025-09-01", "value": "4.4"},
        ],
    )
    assert "## FRED: Unemployment Rate (UNRATE)" in rendered
    assert "- Units: %" in rendered
    assert "- Frequency: Monthly (SA)" in rendered
    assert "- Window: 2025-07-02 to 2025-09-30" in rendered
    assert "**Latest:** 4.4 (2025-09-01)" in rendered
    assert "**Change from 2025-06-01 to 2025-09-01:** +0.30 (+7.32%), from 4.1" in rendered
    assert "| 2025-06-01 | 4.1 |" in rendered
    assert "2025-08-01" not in rendered


def test_format_fred_macro_report_edge_cases() -> None:
    empty = format_fred_macro_report(
        series_id="UNRATE",
        title="Unemployment Rate",
        units="%",
        frequency="Monthly",
        seasonal="",
        start_date="2025-07-02",
        curr_date="2025-09-30",
        pit="2025-09-30",
        observations=[{"date": "2025-08-01", "value": "."}],
    )
    assert "- Frequency: Monthly\n" in empty
    assert "No observations for UNRATE in this window at the 2025-09-30 vintage" in empty

    long_obs = [
        {"date": f"2025-01-{(index % 28) + 1:02d}", "value": str(index)}
        for index in range(15)
    ]
    truncated = format_fred_macro_report(
        series_id="UNRATE",
        title="T",
        units="u",
        frequency="f",
        seasonal="",
        start_date="2025-01-01",
        curr_date="2025-12-31",
        pit="2025-12-31",
        observations=long_obs,
        max_rows=10,
    )
    assert "_(showing the most recent 10 of 15 observations)_" in truncated
    assert len([line for line in truncated.splitlines() if line.startswith("| 2025")]) == 10

    zero_base = format_fred_macro_report(
        series_id="UNRATE",
        title="T",
        units="u",
        frequency="f",
        seasonal="",
        start_date="2025-01-01",
        curr_date="2025-12-31",
        pit="2025-12-31",
        observations=[
            {"date": "2025-01-01", "value": "0"},
            {"date": "2025-02-01", "value": "1"},
        ],
    )
    assert "**Change from 2025-01-01 to 2025-02-01:** +1.00, from 0" in zero_base
    assert "%" not in zero_base.split("**Change")[1].splitlines()[0]
