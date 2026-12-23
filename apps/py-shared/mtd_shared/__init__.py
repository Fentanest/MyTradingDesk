"""Shared Python infrastructure for MyTradingDesk services.

Modules under ``mtd_shared`` provide the single source of truth for
infrastructure shared by the TradingAgents and context-service packages:
outbound IPv4-only egress, FastAPI HTTP error envelopes, owner-only credential
file loading, and the credential observation ledger.
"""

from __future__ import annotations

__all__ = ["credential_observability", "http_errors", "net_egress", "secret_files"]
