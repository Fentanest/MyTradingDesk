from __future__ import annotations

from tradingagents.doc_sync_registry import DATA_SOURCE_DOC_SYNC_REGISTRY


def test_data_source_doc_sync_registry_covers_primary_context_and_market_sources():
    expected_keys = {
        "source_progress",
        "context_bundle_bridge",
        "advanced_market_data",
        "korea_sources",
        "korea_sources_http",
        "korea_sources_endpoints",
        "korea_sources_naver",
        "korea_sources_policy",
        "korea_sources_thinkpool",
        "korea_sources_community",
        "korea_sources_toss",
        "opendart",
        "krx_openapi",
        "sec_sources",
        "stocktwits",
        "reddit",
        "y_finance",
        "yfinance_news",
        "google_news",
        # Added by the upstream v0.3.1 merge (0.3.1+kr).
        "fred",
        "polymarket",
        "symbol_utils",
        "market_data_validator",
        "vendor_errors",
    }

    assert expected_keys == {entry.key for entry in DATA_SOURCE_DOC_SYNC_REGISTRY}
