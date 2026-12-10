"""IPv4-only DNS selection for outbound provider HTTP.

The deployed context-service container has no IPv6 address, so every AAAA
lookup is an unanswered query that stalls the request. Three independent
egress paths exist:

* urllib3 (``requests``) resolves through ``allowed_gai_family`` — pinned to
  ``AF_INET`` directly.
* ``urllib.request`` (``kr_krx.py``, ``us_reddit.py``, ``us_stocktwits.py``)
  calls the stdlib ``socket.getaddrinfo`` with ``AF_UNSPEC`` — wrapped to force
  ``AF_INET`` for non-IPv6-literal hosts only.
* ``curl_cffi`` (``yfinance`` and the StockTwits first stage) resolves in
  c-ares, bypassing the stdlib — its ``CurlOpt.IPRESOLVE`` default is pinned to
  ``CURL_IPRESOLVE_V4``.

Explicit IPv6 literals and callers that already chose ``AF_INET6`` keep their
family, so local/test uses of ``::1`` remain intact.
"""

from __future__ import annotations

import ipaddress
import socket
from collections.abc import Callable
from typing import Any

_ORIGINAL_GETADDRINFO: Callable[..., Any] | None = None
_GETADDRINFO_INSTALLED = False
_CURL_INSTALLED = False

# libcurl's CURL_IPRESOLVE_V4.
_CURL_IPRESOLVE_V4 = 1


def _explicit_ipv6_literal(host: Any) -> bool:
    if isinstance(host, bytes):
        try:
            host = host.decode("ascii")
        except UnicodeDecodeError:
            return False
    if not isinstance(host, str):
        return False
    # Strip an RFC 6874 scope id before literal parsing.
    candidate = host.split("%", 1)[0]
    try:
        return ipaddress.ip_address(candidate).version == 6
    except ValueError:
        return False


def _ipv4_only_getaddrinfo(
    host: Any,
    port: Any,
    family: int = 0,
    type: int = 0,
    proto: int = 0,
    flags: int = 0,
) -> Any:
    if (
        family == socket.AF_UNSPEC
        and host is not None
        and not _explicit_ipv6_literal(host)
    ):
        family = socket.AF_INET
    assert _ORIGINAL_GETADDRINFO is not None
    return _ORIGINAL_GETADDRINFO(host, port, family, type, proto, flags)


def _install_getaddrinfo() -> None:
    global _ORIGINAL_GETADDRINFO, _GETADDRINFO_INSTALLED

    if _GETADDRINFO_INSTALLED:
        return
    # A previous install may have run before this module reloaded; unwrap only
    # our own wrapper so a plain stdlib function is always captured.
    current = socket.getaddrinfo
    if getattr(current, "_mtd_ipv4_only", False):
        current = getattr(current, "_mtd_original", current)
    _ORIGINAL_GETADDRINFO = current
    wrapped = _ipv4_only_getaddrinfo
    wrapped._mtd_ipv4_only = True  # type: ignore[attr-defined]
    wrapped._mtd_original = current  # type: ignore[attr-defined]
    socket.getaddrinfo = wrapped
    _GETADDRINFO_INSTALLED = True


def _install_curl_ipv4() -> None:
    global _CURL_INSTALLED

    if _CURL_INSTALLED:
        return
    try:
        from curl_cffi import CurlOpt
        from curl_cffi.requests import session as curl_session
    except (ImportError, AttributeError):
        return

    base_init = curl_session.BaseSession.__init__
    if getattr(base_init, "_mtd_ipv4_only", False):
        _CURL_INSTALLED = True
        return

    def __init__(self: Any, *args: Any, **kwargs: Any) -> None:
        # curl_cffi builds a c-ares resolver per session. Leave callers that
        # already chose a policy untouched.
        curl_options = kwargs.get("curl_options")
        if not isinstance(curl_options, dict) or CurlOpt.IPRESOLVE not in curl_options:
            kwargs["curl_options"] = {
                **(curl_options or {}),
                CurlOpt.IPRESOLVE: _CURL_IPRESOLVE_V4,
            }
        base_init(self, *args, **kwargs)

    __init__._mtd_ipv4_only = True  # type: ignore[attr-defined]
    curl_session.BaseSession.__init__ = __init__
    _CURL_INSTALLED = True


def install_ipv4_only() -> None:
    import urllib3.util.connection as urllib3_connection

    urllib3_connection.allowed_gai_family = lambda: socket.AF_INET
    _install_getaddrinfo()
    _install_curl_ipv4()


def allowed_gai_family() -> int:
    """Return urllib3's current family selector (read-only test hook)."""
    import urllib3.util.connection as urllib3_connection

    return urllib3_connection.allowed_gai_family()
