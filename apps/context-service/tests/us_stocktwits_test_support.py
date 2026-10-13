from __future__ import annotations

from service.providers.adapters import us_stocktwits

from us_stocktwits_payload_support import build_stocktwits_payload


def render_stocktwits_messages(monkeypatch) -> str:
    monkeypatch.setattr(
        us_stocktwits,
        "fetch_stocktwits_payload",
        lambda ticker, timeout=10.0: build_stocktwits_payload(),
    )
    return us_stocktwits.fetch_stocktwits_messages("NVDA", limit=10)
