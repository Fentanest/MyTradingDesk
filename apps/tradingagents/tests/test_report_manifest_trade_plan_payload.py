from .report_manifest_trade_plan_test_support import build_trade_plan_payload


def test_build_structured_report_parses_trade_plan_payload():
    payload = build_trade_plan_payload()

    assert payload["trade_plan"]["entry_price"] == 81500.0
    assert payload["trade_plan"]["take_profit"] == 92000.0
    assert payload["trade_plan"]["invalidators"] == [
        "Revisit if demand guidance slips",
        "Revisit if AI capex cadence weakens",
    ]
    assert payload["trade_plan"]["required_confirmations"] == [
        "Wait for orderly pullback",
        "confirm volume support",
    ]
    assert payload["risk"]["max_loss_assumption"]["price_move"] == 4500.0
    assert payload["sources"]["context_bundle"]["normalized_ticker"] == "005930.KS"
