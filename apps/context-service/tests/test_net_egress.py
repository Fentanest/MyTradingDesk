from __future__ import annotations

import socket

import urllib3.util.connection

from service import net_egress


def test_install_ipv4_only_pins_urllib3_family(monkeypatch):
    monkeypatch.setattr(
        urllib3.util.connection,
        "allowed_gai_family",
        lambda: socket.AF_INET6,
    )

    net_egress.install_ipv4_only()

    assert net_egress.allowed_gai_family() == socket.AF_INET
    assert urllib3.util.connection.allowed_gai_family() == socket.AF_INET
