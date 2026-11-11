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
