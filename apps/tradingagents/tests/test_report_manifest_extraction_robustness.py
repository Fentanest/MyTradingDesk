from __future__ import annotations

from datetime import datetime

from tradingagents.report_manifest import (
    _coerce_float,
    _extract_markdown_field,
    build_report_manifest,
)


def test_extract_field_tolerates_format_drift():
    # Strict bold form (existing behaviour).
    assert _extract_markdown_field("**Entry Price**: 81500", "Entry Price") == "81500"
    # Colon inside the bold.
    assert _extract_markdown_field("**Entry Price:** 81500", "Entry Price") == "81500"
    # Leading list bullet.
    assert _extract_markdown_field("- **Entry Price**: 81500", "Entry Price") == "81500"
    # Em-dash separator.
    assert _extract_markdown_field("**Entry Price** — 81500", "Entry Price") == "81500"
    # Plain (no bold) line.
    assert _extract_markdown_field("Entry Price: 81500", "Entry Price") == "81500"
    # Case-insensitive label.
    assert _extract_markdown_field("**entry price**: 81500", "Entry Price") == "81500"
    # Missing field stays None.
    assert _extract_markdown_field("**Action**: BUY", "Entry Price") is None


def test_coerce_float_handles_currency_units_and_ranges():
    assert _coerce_float("81500") == 81500.0
    assert _coerce_float("81,500") == 81500.0
    assert _coerce_float("₩81,500") == 81500.0
    assert _coerce_float("81,500원") == 81500.0
    assert _coerce_float("$123.45") == 123.45
    assert _coerce_float("약 81,500") == 81500.0
    assert _coerce_float("KRW 81500") == 81500.0
    # Range → midpoint.
    assert _coerce_float("80,000 - 82,000") == 81000.0
    assert _coerce_float("~ 50000") == 50000.0
    assert _coerce_float("n/a") is None
    assert _coerce_float(None) is None


def test_manifest_extracts_prices_from_drifted_markdown():
    # An LLM that bolds/labels differently must still yield numeric entry/stop.
    final_state = {
        "trader_investment_plan": (
            "- **Action:** BUY\n"
            "- **Entry Price:** ₩81,500\n"
            "- **Stop Loss** — 77,000원\n"
            "- **Position Sizing:** 25%"
        ),
        "final_trade_decision": (
            "**Rating**: OVERWEIGHT\n"
            "Price Target: 90,000 - 94,000\n"
            "**Time Horizon**: 3M"
        ),
    }
    manifest = build_report_manifest(
        final_state,
        ticker="005930.KS",
        analysis_date="2026-05-24",
        generated_at=datetime(2026, 5, 24, 9, 0, 0),
        run_id="run-drift",
        market_profile="kr",
        signal="BUY",
    )
    plan = manifest["trade_plan"]
    assert plan["entry_price"] == 81500.0
    assert plan["stop_loss"] == 77000.0
    # Range target → midpoint.
    assert plan["price_target"] == 92000.0
    assert plan["time_horizon"] == "3M"
