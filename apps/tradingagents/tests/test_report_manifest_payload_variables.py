from __future__ import annotations

from tradingagents.report_manifest import build_report_variable_name

from .report_manifest_io_test_support import build_sample_manifest


def test_build_report_manifest_extracts_entry_exit_variables():
    manifest = build_sample_manifest()

    assert manifest["ticker"] == "005930.KS"
    assert manifest["signal"] == "BUY"
    assert manifest["research_plan"]["strongest_bull_reason"] == "AI memory cycle remains strong"
    assert manifest["research_plan"]["adjacent_alternative"] == "HOLD"
    assert manifest["trade_plan"]["entry_price"] == 81500.0
    assert manifest["trade_plan"]["stop_loss"] == 77000.0
    assert manifest["trade_plan"]["action_now"] == "Add on orderly pullbacks"
    assert manifest["trade_plan"]["size_bias"] == "Medium starter"
    assert manifest["trade_plan"]["price_target"] == 92000.0
    assert manifest["variables"]["entry"]["name"] == build_report_variable_name(
        "ENTRY_SIGNAL",
        "2026-05-21",
        "005930.KS",
    )
    assert manifest["variables"]["entry"]["fields"]["action"] == "SCALE_IN"
    assert manifest["variables"]["exit"]["fields"]["rating"] == "ACCUMULATE"
    assert "entry_price=81500" in manifest["variables"]["entry"]["value"]
    assert "price_target=92000" in manifest["variables"]["exit"]["value"]
