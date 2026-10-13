from __future__ import annotations

from urllib.error import HTTPError

from service.providers.adapters import us_stocktwits

from us_stocktwits_transport_support import install_failing_urlopen


def test_forbidden_response_keeps_cloudflare_wording(monkeypatch):
    install_failing_urlopen(monkeypatch, HTTPError("url", 403, "forbidden", {}, None))

    summary = us_stocktwits.fetch_stocktwits_messages("NVDA")

    assert summary == (
        "<stocktwits unavailable: public StockTwits stream is currently "
        "protected by Cloudflare for this network path>"
    )


def test_other_http_status_reports_the_code(monkeypatch):
    install_failing_urlopen(monkeypatch, HTTPError("url", 503, "down", {}, None))

    summary = us_stocktwits.fetch_stocktwits_messages("NVDA")

    assert summary == "<stocktwits unavailable: HTTP 503>"
