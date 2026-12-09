"""IPv4-only DNS selection for outbound provider HTTP.

The deployed context-service container has no IPv6 address. urllib3 resolves
every new connection with getaddrinfo(), which also asks for AAAA records; the
container DNS path does not answer those, so each attempt stalls for seconds.
Pinning urllib3's family selection to AF_INET removes only the unusable query
and keeps every request adapter (requests.Session included) unchanged.
"""

from __future__ import annotations

import socket


def install_ipv4_only() -> None:
    import urllib3.util.connection as urllib3_connection

    urllib3_connection.allowed_gai_family = lambda: socket.AF_INET


def allowed_gai_family() -> int:
    """Return urllib3's current family selector (read-only test hook)."""
    import urllib3.util.connection as urllib3_connection

    return urllib3_connection.allowed_gai_family()
