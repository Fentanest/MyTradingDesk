from __future__ import annotations

from kr_short_interest_callback_support import build_short_interest_fake_get
from service.providers.adapters import kr_microstructure


def install_short_interest_request_fakes(monkeypatch) -> None:
    monkeypatch.setattr(
        kr_microstructure, "_OPEN_TRADING_API_BASE_URL", "http://api-gateway:2997/api"
    )
    monkeypatch.setattr(kr_microstructure.requests, "get", build_short_interest_fake_get())
