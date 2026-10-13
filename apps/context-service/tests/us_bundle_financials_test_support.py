from __future__ import annotations

from service.providers import us as us_provider


def patch_forbid_nonfinancial_us_bundle_sources(monkeypatch) -> None:
    def _unexpected(label: str):
        return lambda *args, **kwargs: (_ for _ in ()).throw(AssertionError(f"{label} should not run"))

    monkeypatch.setattr(us_provider, "get_news_yfinance", _unexpected("company news"))
    monkeypatch.setattr(us_provider, "get_global_news_yfinance", _unexpected("global news"))
    monkeypatch.setattr(us_provider, "get_broker_reports", _unexpected("reports"))
