from __future__ import annotations

import http.client
from urllib.error import URLError

import pytest

from service.providers.adapters import us_stocktwits

from us_stocktwits_transport_support import install_failing_urlopen


@pytest.mark.parametrize(
    "exc",
    [
        # chunked-transfer failures are HTTPException, not URLError (#1024)
        http.client.IncompleteRead(b""),
        http.client.BadStatusLine("garbage"),
        URLError("dns failure"),
        TimeoutError("slow"),
        ConnectionResetError("peer reset"),
    ],
)
def test_transport_errors_degrade_to_placeholder(monkeypatch, exc):
    install_failing_urlopen(monkeypatch, exc)

    summary = us_stocktwits.fetch_stocktwits_messages("NVDA")

    assert summary.startswith("<stocktwits unavailable")
