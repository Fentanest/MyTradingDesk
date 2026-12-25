"""Thin smoke shim: canonical IPv4 egress tests live in apps/py-shared/tests."""

from __future__ import annotations

import importlib
import socket

import urllib3.util.connection


def test_tradingagents_net_egress_delegates_to_the_shared_module(monkeypatch):
    net_egress = importlib.import_module("tradingagents.net_egress")
    shared = importlib.import_module("mtd_shared.net_egress")

    assert net_egress is shared
    assert callable(net_egress.install_ipv4_only)
    assert callable(net_egress.allowed_gai_family)

    original_getaddrinfo = socket.getaddrinfo
    original_family = urllib3.util.connection.allowed_gai_family
    monkeypatch.setattr(net_egress, "_GETADDRINFO_INSTALLED", False)
    monkeypatch.setattr(net_egress, "_CURL_INSTALLED", False)
    monkeypatch.setattr(net_egress, "_ORIGINAL_GETADDRINFO", None)
    monkeypatch.setattr(
        urllib3.util.connection, "allowed_gai_family", lambda: socket.AF_INET6
    )
    try:
        net_egress.install_ipv4_only()
        assert net_egress.allowed_gai_family() == socket.AF_INET
    finally:
        socket.getaddrinfo = original_getaddrinfo
        urllib3.util.connection.allowed_gai_family = original_family
