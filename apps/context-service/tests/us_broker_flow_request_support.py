from __future__ import annotations

from service.providers.adapters import us_microstructure
from us_broker_flow_ticker_support import FakeBrokerFlowTicker


def install_broker_flow_ticker_fake(monkeypatch) -> None:
    monkeypatch.setattr(us_microstructure.yf, "Ticker", lambda ticker: FakeBrokerFlowTicker())
