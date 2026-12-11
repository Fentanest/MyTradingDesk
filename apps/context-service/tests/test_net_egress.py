from __future__ import annotations

import importlib
import socket
import sys
import types

import pytest
import urllib3.util.connection

net_egress = importlib.import_module("service.net_egress")


@pytest.fixture(autouse=True)
def _reset_install_guards(monkeypatch):
    monkeypatch.setattr(net_egress, "_GETADDRINFO_INSTALLED", False)
    monkeypatch.setattr(net_egress, "_CURL_INSTALLED", False)
    monkeypatch.setattr(net_egress, "_ORIGINAL_GETADDRINFO", None)


def test_install_ipv4_only_pins_urllib3_family(monkeypatch):
    monkeypatch.setattr(
        urllib3.util.connection,
        "allowed_gai_family",
        lambda: socket.AF_INET6,
    )

    net_egress.install_ipv4_only()

    assert net_egress.allowed_gai_family() == socket.AF_INET
    assert urllib3.util.connection.allowed_gai_family() == socket.AF_INET


def test_getaddrinfo_forces_ipv4_for_names_and_preserves_ipv6(monkeypatch):
    net_egress.install_ipv4_only()

    calls: list[tuple[object, int]] = []

    def spy(host, port, family=0, type=0, proto=0, flags=0):
        calls.append((host, family))
        return []

    monkeypatch.setattr(net_egress, "_ORIGINAL_GETADDRINFO", spy)

    socket.getaddrinfo("example.com", 443, 0)
    assert calls[-1] == ("example.com", socket.AF_INET)

    socket.getaddrinfo(b"example.com", 443, socket.AF_UNSPEC)
    assert calls[-1] == (b"example.com", socket.AF_INET)

    socket.getaddrinfo("::1", 443, 0)
    assert calls[-1] == ("::1", socket.AF_UNSPEC)

    socket.getaddrinfo("fe80::1%eth0", 443, 0)
    assert calls[-1] == ("fe80::1%eth0", socket.AF_UNSPEC)

    socket.getaddrinfo("example.com", 443, socket.AF_INET6)
    assert calls[-1] == ("example.com", socket.AF_INET6)


def test_install_is_idempotent(monkeypatch):
    net_egress.install_ipv4_only()
    first = socket.getaddrinfo

    net_egress.install_ipv4_only()

    assert socket.getaddrinfo is first
    assert getattr(first, "_mtd_original", None) is not first


def _fake_curl_modules(monkeypatch):
    curl = types.ModuleType("curl_cffi")

    class CurlOpt:
        IPRESOLVE = "IPRESOLVE"

    class BaseSession:
        def __init__(self, curl_options=None, **kwargs):
            self.curl_options = curl_options
            self.kwargs = kwargs

    requests_pkg = types.ModuleType("curl_cffi.requests")
    session_mod = types.ModuleType("curl_cffi.requests.session")
    session_mod.BaseSession = BaseSession
    requests_pkg.session = session_mod
    curl.CurlOpt = CurlOpt
    curl.requests = requests_pkg

    monkeypatch.setitem(sys.modules, "curl_cffi", curl)
    monkeypatch.setitem(sys.modules, "curl_cffi.requests", requests_pkg)
    monkeypatch.setitem(sys.modules, "curl_cffi.requests.session", session_mod)
    return CurlOpt, BaseSession


def test_curl_session_defaults_to_ipv4(monkeypatch):
    CurlOpt, BaseSession = _fake_curl_modules(monkeypatch)

    net_egress._install_curl_ipv4()

    defaults = BaseSession()
    assert defaults.curl_options == {CurlOpt.IPRESOLVE: 1}

    extra = BaseSession(curl_options={"TIMEOUT": 5})
    assert extra.curl_options == {"TIMEOUT": 5, CurlOpt.IPRESOLVE: 1}

    explicit = BaseSession(curl_options={CurlOpt.IPRESOLVE: 6})
    assert explicit.curl_options[CurlOpt.IPRESOLVE] == 6


def test_curl_install_is_idempotent(monkeypatch):
    _, BaseSession = _fake_curl_modules(monkeypatch)

    net_egress._install_curl_ipv4()
    first = BaseSession.__init__
    net_egress._CURL_INSTALLED = False
    net_egress._install_curl_ipv4()

    assert BaseSession.__init__ is first
