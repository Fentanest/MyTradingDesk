from __future__ import annotations

from typing import Any

from service.providers.adapters import us_stocktwits


def disable_curl_cffi(monkeypatch) -> None:
    """Neutralise this service's first-stage fetcher.

    ``fetch_stocktwits_payload`` tries curl_cffi before urllib, so patching
    ``urlopen`` alone would leave the browser-impersonating stage free to hit
    the real network and make these tests non-deterministic.
    """

    def _unavailable(url: str, timeout: float) -> dict[str, Any]:
        raise RuntimeError("curl_cffi disabled for test")

    monkeypatch.setattr(us_stocktwits, "_fetch_payload_via_curl_cffi", _unavailable)


def install_failing_urlopen(monkeypatch, exc: BaseException) -> None:
    """Drive both fetch stages into failure, urllib raising ``exc`` on read."""

    class _Response:
        def __enter__(self):
            return self

        def __exit__(self, *args):
            return False

        def read(self):
            raise exc

    disable_curl_cffi(monkeypatch)
    monkeypatch.setattr(us_stocktwits, "urlopen", lambda req, timeout=None: _Response())


def capture_request_urls(monkeypatch) -> list[str]:
    """Record the URLs the urllib stage asks for, without performing any I/O."""

    urls: list[str] = []
    disable_curl_cffi(monkeypatch)

    def _fake_urlopen(req, timeout=None):
        urls.append(req.full_url)
        raise TimeoutError("stop after capturing the URL")

    monkeypatch.setattr(us_stocktwits, "urlopen", _fake_urlopen)
    return urls
