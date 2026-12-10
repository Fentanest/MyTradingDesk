from service.providers import us


def test_us_bundle_profile_drives_shallower_content_source_arguments(monkeypatch):
    captured: dict[str, dict] = {}

    def capture(name: str, return_value: str = ""):
        def _inner(*args, **kwargs):
            captured[name] = {"args": args, "kwargs": kwargs}
            return return_value or f"{name} ok"

        return _inner

    monkeypatch.setattr(us, "get_news_yfinance", capture("company_news"))
    monkeypatch.setattr(us, "get_global_news_yfinance", capture("global_news"))
    monkeypatch.setattr(us, "fetch_stocktwits_messages", capture("stocktwits"))
    monkeypatch.setattr(us, "fetch_reddit_posts", capture("reddit"))
    monkeypatch.setattr(us, "get_fundamentals", capture("company_overview"))
    monkeypatch.setattr(us, "get_market_microstructure_overview", capture("market_microstructure"))
    monkeypatch.setattr(us, "get_broker_reports", capture("broker_reports"))
    monkeypatch.setattr(us, "get_official_filing_body", capture("official_filing_body"))
    monkeypatch.setattr(us, "get_official_note_sections", capture("official_note_sections"))
    monkeypatch.setattr(us, "_get_us_financial_statements_block", lambda *args, **kwargs: "financials ok")

    us.build_us_bundle("NVDA", "2026-06-16", scope="bundle")

    assert captured["company_news"]["kwargs"]["limit"] == 8
    assert captured["global_news"]["kwargs"]["limit"] == 6
    assert captured["global_news"]["kwargs"]["look_back_days"] == 5
    assert captured["stocktwits"]["kwargs"]["limit"] == 12
    assert captured["stocktwits"]["kwargs"]["timeout"] == 6.0
    assert captured["stocktwits"]["kwargs"]["analysis_date"] == "2026-06-16"
    assert captured["stocktwits"]["kwargs"]["look_back_days"] == 7
    assert captured["reddit"]["kwargs"]["limit_per_sub"] == 3
    assert captured["reddit"]["kwargs"]["timeout"] == 6.0
    assert captured["reddit"]["kwargs"]["inter_request_delay"] == 1.0
    assert captured["reddit"]["kwargs"]["analysis_date"] == "2026-06-16"
    assert captured["reddit"]["kwargs"]["look_back_days"] == 7
    assert captured["company_overview"]["kwargs"]["max_fields"] == 12
    assert captured["broker_reports"]["kwargs"]["limit"] == 2


def test_us_community_panel_passes_each_env_lookback_override(monkeypatch):
    monkeypatch.setenv("CONTEXT_SERVICE_US_PANEL_STOCKTWITS_LOOK_BACK_DAYS", "2")
    monkeypatch.setenv("CONTEXT_SERVICE_US_PANEL_REDDIT_LOOK_BACK_DAYS", "4")
    captured = {}

    def capture(source):
        def fetch(ticker, **kwargs):
            captured[source] = (ticker, kwargs["analysis_date"], kwargs["look_back_days"])
            return ""

        return fetch

    monkeypatch.setattr(us, "fetch_stocktwits_messages", capture("stocktwits"))
    monkeypatch.setattr(us, "fetch_reddit_posts", capture("reddit"))
    us.build_us_bundle("NVDA", "2026-06-16", scope="community")

    assert captured == {
        "stocktwits": ("NVDA", "2026-06-16", 2),
        "reddit": ("NVDA", "2026-06-16", 4),
    }
