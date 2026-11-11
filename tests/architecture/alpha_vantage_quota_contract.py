"""C6 wiring boundary for the metered Alpha Vantage transport.

Conclusion: one Python transport owns the external URL and ledger; the React
board can read its five-field status only through the Gateway. P4d also makes
the transport's seven non-price functions an exact admission set and overwrites
the outbound function parameter from that checked value. Exact static paths are
intentional. Auto-derived allowlists and caller-controlled function mismatches
were rejected because either would approve a price bypass.
"""

from pathlib import Path

from .conftest import normalize_source

ROOT = Path(__file__).resolve().parents[2]
DATAFLOWS = ROOT / "apps/tradingagents/tradingagents/dataflows"
