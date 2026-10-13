from __future__ import annotations

from service.providers import kr as kr_provider

from kr_bundle_normalization_support import install_kr_bundle_normalization_fakes


def test_build_kr_bundle_normalizes_prefixed_kis_ticker_for_provider_calls(monkeypatch):
    captured = install_kr_bundle_normalization_fakes(monkeypatch)

    bundle = kr_provider.build_kr_bundle("A005930", "2026-05-23")

    assert bundle["ticker"] == "A005930"
    assert bundle["requested_ticker"] == "A005930"
    assert bundle["normalized_ticker"] == "005930.KS"
    assert bundle["company_query"] == "005930.KS"
    assert bundle["overview"]["requested_ticker"] == "A005930"
    assert bundle["overview"]["normalized_ticker"] == "005930.KS"
    assert bundle["overview"]["company_query"] == "005930.KS"
    assert captured["listing"] == "005930.KS"
    assert captured["snapshot"] == "005930.KS"
    assert captured["micro"] == "005930.KS"
