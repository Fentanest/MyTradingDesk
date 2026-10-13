from __future__ import annotations

from service.providers.adapters import us_microstructure
from us_broker_flow_request_support import install_broker_flow_ticker_fake


def render_institutional_broker_flow(monkeypatch) -> str:
    install_broker_flow_ticker_fake(monkeypatch)
    return us_microstructure.get_institutional_broker_flow("AAPL", "2026-05-23")
