from __future__ import annotations

import http.client
from urllib.error import HTTPError, URLError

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
def test_urllib_stage_normalises_transport_errors(monkeypatch, exc):
    install_failing_urlopen(monkeypatch, exc)

    with pytest.raises(RuntimeError) as excinfo:
        us_stocktwits._fetch_payload_via_urllib("https://api.stocktwits.test", 1.0)

    assert type(excinfo.value) is RuntimeError
    assert excinfo.value.args[0] == type(exc).__name__
    assert excinfo.value.__cause__ is exc


def test_http_status_clause_still_wins_over_the_oserror_clause(monkeypatch):
    # HTTPError ⊂ URLError ⊂ OSError, so the broadened tuple would swallow the
    # status code if the HTTPError clause were ever reordered after it.
    install_failing_urlopen(monkeypatch, HTTPError("url", 503, "down", {}, None))

    with pytest.raises(us_stocktwits.StocktwitsHTTPError) as excinfo:
        us_stocktwits._fetch_payload_via_urllib("https://api.stocktwits.test", 1.0)

    assert excinfo.value.code == 503
