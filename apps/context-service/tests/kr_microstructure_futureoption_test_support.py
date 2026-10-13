from __future__ import annotations

from kr_microstructure_futureoption_request_support import (
    install_domestic_futureoption_request_fakes,
)
from service.providers.adapters import kr_microstructure


def render_domestic_futureoption_summary(monkeypatch) -> tuple[str, list[str]]:
    requested_urls = install_domestic_futureoption_request_fakes(monkeypatch)
    rendered = kr_microstructure.get_domestic_futureoption_market_summary("005930.KS", "2026-05-23")
    return rendered, requested_urls
