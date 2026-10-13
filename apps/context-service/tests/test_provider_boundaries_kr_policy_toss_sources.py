from __future__ import annotations

from provider_boundaries_test_support import read_adapter_source


def test_context_service_kr_adapter_uses_local_boundary_for_toss_and_policy_sources():
    source = read_adapter_source("kr_sources.py")
    assert "from .kr_policy import fetch_korean_policy_feeds" in source
    assert "from .kr_toss import fetch_toss_stock_community" in source
    assert "from .common_yfinance import yf_retry" in source
    assert "tradingagents.dataflows.stockstats_utils" not in source
