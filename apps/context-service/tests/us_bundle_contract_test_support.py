from __future__ import annotations

from service.providers import us as us_provider
from service.providers.common import SourceBlockResult


def install_us_bundle_contract_fakes(monkeypatch):
    monkeypatch.setattr(us_provider, "get_news_yfinance", lambda *args, **kwargs: "- [2026-05-23] company")
    monkeypatch.setattr(us_provider, "get_global_news_yfinance", lambda *args, **kwargs: "- [2026-05-23] macro")
    monkeypatch.setattr(us_provider, "fetch_stocktwits_messages", lambda *args, **kwargs: "- bullish retail")
    monkeypatch.setattr(us_provider, "fetch_reddit_posts", lambda *args, **kwargs: "- reddit thread")
    monkeypatch.setattr(us_provider, "get_financial_statement_details_sec", lambda *args, **kwargs: "### SEC FS\n- yoy")
    monkeypatch.setattr(us_provider, "get_official_filing_body", lambda *args, **kwargs: "### Filing\n- filing")
    monkeypatch.setattr(us_provider, "get_official_note_sections", lambda *args, **kwargs: "### Notes\n- notes")
    monkeypatch.setattr(us_provider, "get_broker_reports", lambda *args, **kwargs: "### Broker\n- broker")
    monkeypatch.setattr(us_provider, "get_fundamentals", lambda *args, **kwargs: "### Overview\n- company")
    monkeypatch.setattr(us_provider, "get_market_microstructure_overview", lambda *args, **kwargs: "### Options\n- gamma")
    monkeypatch.setattr(us_provider, "get_technical_indicators", lambda *args, **kwargs: "### Technical\n- rsi")
    monkeypatch.setattr(us_provider, "fetch_us_macro_regime", lambda *args, **kwargs: "### Macro\n- rates")
    monkeypatch.setattr(us_provider, "fetch_insider_activity", lambda *args, **kwargs: "### Insider\n- buy")
    monkeypatch.setattr(us_provider, "fetch_alt_data", lambda *args, **kwargs: "### Alt\n- none")
    monkeypatch.setattr(
        us_provider,
        "fetch_fed_prediction_markets",
        lambda *args, **kwargs: SourceBlockResult(
            block="### Prediction\n- ok",
            status="ok",
            fetched_at="2026-05-23T20:30:00Z",
            metadata={
                "topics": {
                    "next_fomc": {"status": "ok", "price_source": "clob", "block": "- hold", "fetched_at": "2026-05-23T20:30:00Z"},
                    "annual_cuts": {"status": "ok", "price_source": "clob", "block": "- two", "fetched_at": "2026-05-23T20:30:00Z"},
                }
            },
        ),
    )
    monkeypatch.setattr(
        us_provider,
        "fetch_fed_funds_curve",
        lambda *args, **kwargs: SourceBlockResult(
            block="### ZQ\n- curve",
            status="ok",
            metadata={"quote_source": "yfinance", "contracts": []},
        ),
    )
    monkeypatch.setattr(us_provider, "build_statement_history_groups", lambda *args, **kwargs: [])
