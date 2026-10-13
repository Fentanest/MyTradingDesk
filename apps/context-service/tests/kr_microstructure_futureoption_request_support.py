from __future__ import annotations

from kr_microstructure_futureoption_payload_support import (
    build_domestic_futureoption_payloads,
)
from kr_microstructure_futureoption_response_support import FakeResponse
from service.providers.adapters import kr_microstructure


def install_domestic_futureoption_request_fakes(monkeypatch) -> list[str]:
    payloads = build_domestic_futureoption_payloads()
    requested_urls: list[str] = []

    def fake_get(url, params=None, **kwargs):
        del params, kwargs
        requested_urls.append(url)
        for suffix, payload in payloads.items():
            if url.endswith(suffix):
                return FakeResponse(payload)
        raise AssertionError(f"unexpected url {url}")

    monkeypatch.setattr(kr_microstructure, "_OPEN_TRADING_API_BASE_URL", "http://api-gateway:2997/api")
    monkeypatch.setattr(kr_microstructure.requests, "get", fake_get)
    return requested_urls
