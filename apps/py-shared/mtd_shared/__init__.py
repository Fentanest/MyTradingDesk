"""Shared Python infrastructure for MyTradingDesk services.

Modules under ``mtd_shared`` provide the single source of truth for
infrastructure shared by the TradingAgents and context-service packages:
outbound IPv4-only egress, FastAPI HTTP error envelopes, HTTP retry parsing,
owner-only credential file loading, Reddit HTML text cleanup, KRX tick sizes,
and the credential observation ledger.
"""

from __future__ import annotations

__all__ = [
    "credential_observability",
    "http_errors",
    "http_retry",
    "krx_ticks",
    "net_egress",
    "secret_files",
    "text_utils",
]
