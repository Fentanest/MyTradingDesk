"""Removed broker owners must not return to the WTS entrypoint."""
from pathlib import Path

RUST = Path(__file__).resolve().parents[2] / "apps/open-trading-api/core-engine-rust/src"


def test_wts_main_keeps_removed_broker_owner_boundaries():
    main = (RUST / "main.rs").read_text()
    assert "mod us_chart_reconcile;" not in main
    assert "us_ticker_identity::migration" not in main
