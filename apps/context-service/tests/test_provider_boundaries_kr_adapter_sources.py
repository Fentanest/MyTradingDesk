from __future__ import annotations

from provider_boundaries_test_support import read_adapter_source


def test_context_service_kr_adapter_uses_local_boundary_for_naver_and_thinkpool_sources():
    source = read_adapter_source("kr_sources.py")
    assert "tradingagents.dataflows" not in source
    assert "fetch_naver_finance_company_news" in source
    assert "fetch_naver_stock_discussion" in source
    assert "fetch_thinkpool_issue_news_report_snapshot" in source
    assert "fetch_thinkpool_stock_discussion" in source
    assert "from .kr_krx import get_listing_info_krx, get_market_snapshot_krx, resolve_korean_ticker_symbol" in source
    assert "from .kr_microstructure import (" in source
    assert "get_domestic_price_snapshot_ls" in source
    assert "get_market_microstructure_overview" in source
    assert "from .kr_official import (" in source
    assert "from .kr_naver import fetch_naver_finance_company_news, fetch_naver_stock_discussion" in source
    assert "from .kr_research import (" in source
    assert "get_broker_reports" in source
    assert "get_earnings_call_transcript_with_options" in source
    assert "def get_earnings_call_transcript(" in source
    assert "from .kr_thinkpool import fetch_thinkpool_issue_news_report_snapshot, fetch_thinkpool_stock_discussion" in source
