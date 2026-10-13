from __future__ import annotations

from service.providers import kr as kr_provider

from kr_bundle_content_capture_support import install_kr_bundle_content_capture_fakes
from kr_bundle_reference_capture_support import install_kr_bundle_reference_capture_fakes


def install_kr_bundle_normalization_fakes(monkeypatch):
    monkeypatch.setattr(
        kr_provider,
        "resolve_korean_ticker_symbol",
        lambda ticker, curr_date=None: "005930.KS",
    )
    monkeypatch.setattr(kr_provider, "_resolve_company_query", lambda ticker: ticker)
    captured: dict[str, str] = {}
    install_kr_bundle_content_capture_fakes(monkeypatch, captured)
    install_kr_bundle_reference_capture_fakes(monkeypatch, captured)
    return captured
