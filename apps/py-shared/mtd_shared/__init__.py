"""Shared Python infrastructure for MyTradingDesk services.

Modules under ``mtd_shared`` provide the single source of truth for
infrastructure shared by the TradingAgents and context-service packages:
outbound IPv4-only egress, FastAPI HTTP error envelopes, HTTP retry parsing,
owner-only credential file loading, Reddit HTML text cleanup, KRX tick sizes,
Korean web text/date/Naver helpers, Korean Toss/ThinkPool/policy pure parsers,
StockTwits pure normalization/rendering, FRED pure catalog/observation helpers,
API-key redaction, OpenDART pure parsers and formatters, disclosure note-section
detection, SEC XBRL/filing parsing, KRX OpenAPI pure catalog/row/formatting
helpers, canonical symbol guards, and the credential observation ledger.
"""

from __future__ import annotations

__all__ = [
    "credential_observability",
    "disclosure_notes",
    "fred_core",
    "http_errors",
    "http_retry",
    "kr_naver_core",
    "kr_policy_core",
    "kr_thinkpool_core",
    "kr_toss_core",
    "kr_web_common",
    "krx_openapi_core",
    "krx_ticks",
    "net_egress",
    "opendart_core",
    "redaction",
    "sec_xbrl_core",
    "secret_files",
    "symbols",
    "text_utils",
    "us_stocktwits_core",
]
