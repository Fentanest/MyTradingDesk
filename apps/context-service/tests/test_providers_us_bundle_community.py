from __future__ import annotations

from service.providers import us as us_provider
from service.providers.common import is_placeholder


def test_build_us_bundle_exposes_typed_community_entries(monkeypatch):
    monkeypatch.setattr(us_provider, "get_news_yfinance", lambda *args, **kwargs: "")
    monkeypatch.setattr(us_provider, "get_global_news_yfinance", lambda *args, **kwargs: "")
    monkeypatch.setattr(
        us_provider,
        "fetch_stocktwits_messages",
        lambda *args, **kwargs: (
            "Bullish: 1 (50%) · Bearish: 0 (0%) · Unlabeled: 1 · Total: 2 most-recent messages\n\n"
            "[2026-05-23T02:54:09Z · @Barsofgreen · no-label] 첫 메시지\n"
            "[2026-05-23T02:52:04Z · @topstockalerts · Bullish] 둘째 메시지"
        ),
    )
    monkeypatch.setattr(us_provider, "fetch_reddit_posts", lambda *args, **kwargs: "")
    monkeypatch.setattr(us_provider, "get_financial_statement_details_sec", lambda *args, **kwargs: "")
    monkeypatch.setattr(us_provider, "get_official_filing_body", lambda *args, **kwargs: "")
    monkeypatch.setattr(us_provider, "get_official_note_sections", lambda *args, **kwargs: "")
    monkeypatch.setattr(us_provider, "get_broker_reports", lambda *args, **kwargs: "")
    monkeypatch.setattr(us_provider, "get_fundamentals", lambda *args, **kwargs: "")
    monkeypatch.setattr(us_provider, "get_market_microstructure_overview", lambda *args, **kwargs: "")

    bundle = us_provider.build_us_bundle("NVDA", "2026-05-23", scope="community")

    meta = bundle["panels"]["community"]["meta"]
    assert meta["item_count"] == 2
    assert meta["community_entries"][0]["author"] == "Barsofgreen"
    assert meta["community_entries"][1]["sentiment"] == "Bullish"


def test_reddit_failure_is_visible_without_a_fake_community_entry(monkeypatch):
    reddit = "<Reddit unavailable for NVDA: HTTP 429>"
    stocktwits = ["[2026-05-23T02:54:09Z · @reader · Bullish] a real message"]
    monkeypatch.setattr(us_provider, "fetch_reddit_posts", lambda *args, **kwargs: reddit)
    monkeypatch.setattr(us_provider, "fetch_stocktwits_messages", lambda *args, **kwargs: stocktwits[0])

    panel = us_provider.build_us_bundle("NVDA", "2026-05-23", scope="community")["panels"]["community"]
    assert reddit in panel["markdown"]
    assert not is_placeholder(panel["markdown"])
    assert [entry["excerpt"] for entry in panel["meta"]["community_entries"]] == ["a real message"]
    assert {source["source"]: source["status"] for source in panel["sources"]} == {
        "StockTwits": "ok", "Reddit": "unavailable",
    }

    stocktwits[0] = "<stocktwits unavailable: HTTP 503>"
    panel = us_provider.build_us_bundle("NVDA", "2026-05-23", scope="community")["panels"]["community"]
    assert is_placeholder(panel["markdown"])
    assert panel["status"] == "empty"
    assert panel["meta"]["community_entries"] == []

    for healthy_empty in ("", "<no StockTwits messages found for $NVDA in this window>"):
        stocktwits[0] = healthy_empty
        panel = us_provider.build_us_bundle("NVDA", "2026-05-23", scope="community")["panels"]["community"]
        assert panel["markdown"] == reddit
        assert is_placeholder(panel["markdown"])
        assert panel["status"] == "empty"
        assert panel["meta"]["community_entries"] == []
