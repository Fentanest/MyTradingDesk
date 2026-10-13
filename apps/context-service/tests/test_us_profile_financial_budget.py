from service.providers import us


def test_us_bundle_profile_drives_shallower_financial_and_microstructure_arguments(monkeypatch):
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

    def fake_financials(ticker: str, analysis_date: str, *, max_lines_per_section: int = 12) -> str:
        captured["financial_statements"] = {
            "args": (ticker, analysis_date),
            "kwargs": {"max_lines_per_section": max_lines_per_section},
        }
        return "financials ok"

    monkeypatch.setattr(us, "_get_us_financial_statements_block", fake_financials)

    us.build_us_bundle("NVDA", "2026-06-16", scope="bundle")

    assert captured["financial_statements"]["kwargs"]["max_lines_per_section"] == 6
    assert captured["official_filing_body"]["kwargs"]["max_headings"] == 6
    assert captured["official_filing_body"]["kwargs"]["max_paragraphs"] == 8
    assert captured["official_note_sections"]["kwargs"]["max_sections"] == 6
    assert captured["official_note_sections"]["kwargs"]["max_paragraphs"] == 8
    assert captured["market_microstructure"]["kwargs"]["options_expiries_limit"] == 1
