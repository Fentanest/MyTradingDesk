from __future__ import annotations

from kr_short_interest_request_support import install_short_interest_request_fakes
from service.providers.adapters import kr_microstructure


def render_short_interest_data(monkeypatch) -> str:
    install_short_interest_request_fakes(monkeypatch)
    return kr_microstructure.get_short_interest_data("005930.KS", "2026-05-23")
