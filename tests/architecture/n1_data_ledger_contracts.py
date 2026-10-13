"""Static ownership and fail-closed contracts for the N1 dual ledgers.

The gateway may collect exact calendar evidence, but only core-engine projects
the canonical calendar and series-date ledgers. Product reads consume that
projection without a broker call. Reconcile caps retain the last good snapshot;
weakening a cap into partial publication is forbidden.
"""

from pathlib import Path

import yaml


ROOT = Path(__file__).resolve().parents[2]
GO_CALENDAR = ROOT / "apps/open-trading-api/api-gateway-go/handlers/market_calendar.go"
GO_FRESHNESS = ROOT / "apps/open-trading-api/api-gateway-go/handlers/market_index_freshness.go"
RUST_LEDGER = ROOT / "apps/open-trading-api/core-engine-rust/src/data_integrity_ledger.rs"


def test_market_freshness_reads_the_canonical_ledger_without_toss_or_provider_io():
    calendar = GO_CALENDAR.read_text(encoding="utf-8")
    freshness = GO_FRESHNESS.read_text(encoding="utf-8")

    assert '"market-ledger.json"' in calendar
    assert "readMarketLedger" in calendar
    assert "d.Toss" not in freshness
    assert ".Call(" not in freshness
    assert "day.Source" in freshness
