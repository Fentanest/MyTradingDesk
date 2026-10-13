from __future__ import annotations

from service.providers import us as us_provider


def test_build_us_bundle_financials_scope_does_not_substitute_vendor_when_sec_is_unavailable(monkeypatch):
    monkeypatch.setattr(
        us_provider,
        "get_financial_statement_details_sec",
        lambda *args, **kwargs: "<SEC XBRL financial statements unavailable: 403>",
    )
    monkeypatch.setattr(us_provider, "fetch_insider_activity", lambda *args, **kwargs: "")
    monkeypatch.setattr(us_provider, "fetch_alt_data", lambda *args, **kwargs: "")
    monkeypatch.setattr(us_provider, "build_statement_history_groups", lambda *args, **kwargs: [])

    bundle = us_provider.build_us_bundle("AAPL", "2026-02-15", scope="financials")

    assert bundle["panels"]["financials"]["status"] == "empty"
    assert "SEC XBRL financial statements unavailable" in bundle["panels"]["financials"]["markdown"]
    assert "Yahoo" not in bundle["panels"]["financials"]["markdown"]
