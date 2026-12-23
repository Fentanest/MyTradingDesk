from __future__ import annotations

import socket
import sys
import types

import mtd_shared.net_egress as net_egress
import pytest
import urllib3.util.connection


@pytest.fixture(autouse=True)
def _reset_install_guards(monkeypatch):
    monkeypatch.setattr(net_egress, "_GETADDRINFO_INSTALLED", False)
    monkeypatch.setattr(net_egress, "_CURL_INSTALLED", False)
    monkeypatch.setattr(net_egress, "_ORIGINAL_GETADDRINFO", None)
    original_getaddrinfo = socket.getaddrinfo
    original_family = urllib3.util.connection.allowed_gai_family
    yield
    socket.getaddrinfo = original_getaddrinfo
    urllib3.util.connection.allowed_gai_family = original_family


@pytest.mark.parametrize(
    ("host", "expected"),
    [
        ("::1", True),
        (b"::1", True),
        ("fe80::1%eth0", True),
        ("2001:db8::1%25eth0", True),
        ("127.0.0.1", False),
        ("example.com", False),
        (b"example.com", False),
        ("not::valid", False),
        (b"\xff", False),
        (None, False),
    ],
)
def test_explicit_ipv6_literal(host, expected: bool) -> None:
    assert net_egress._explicit_ipv6_literal(host) is expected


def test_ipv4_only_getaddrinfo_forces_ipv4_and_preserves_ipv6(monkeypatch):
    calls: list[tuple[object, object, int]] = []

    def spy(host, port, family=0, type=0, proto=0, flags=0):
        calls.append((host, port, family))
        return []

    monkeypatch.setattr(net_egress, "_ORIGINAL_GETADDRINFO", spy)

    assert net_egress._ipv4_only_getaddrinfo("example.com", 443, 0) == []
    assert calls[-1] == ("example.com", 443, socket.AF_INET)

    assert net_egress._ipv4_only_getaddrinfo(
        b"example.com", 443, socket.AF_UNSPEC
    ) == []
    assert calls[-1] == (b"example.com", 443, socket.AF_INET)

    assert net_egress._ipv4_only_getaddrinfo("::1", 443, 0) == []
    assert calls[-1] == ("::1", 443, socket.AF_UNSPEC)

    assert net_egress._ipv4_only_getaddrinfo("fe80::1%eth0", 443, 0) == []
    assert calls[-1] == ("fe80::1%eth0", 443, socket.AF_UNSPEC)

    assert (
        net_egress._ipv4_only_getaddrinfo("example.com", 443, socket.AF_INET6)
        == []
    )
    assert calls[-1] == ("example.com", 443, socket.AF_INET6)

    assert net_egress._ipv4_only_getaddrinfo(None, 443, 0) == []
    assert calls[-1] == (None, 443, 0)


def test_install_ipv4_only_pins_urllib3_family_and_is_idempotent(monkeypatch):
    monkeypatch.setattr(
        urllib3.util.connection,
        "allowed_gai_family",
        lambda: socket.AF_INET6,
    )

    net_egress.install_ipv4_only()
    first = socket.getaddrinfo

    assert net_egress.allowed_gai_family() == socket.AF_INET
    assert urllib3.util.connection.allowed_gai_family() == socket.AF_INET
    assert getattr(first, "_mtd_ipv4_only", False) is True
    assert net_egress._GETADDRINFO_INSTALLED is True

    net_egress.install_ipv4_only()

    assert socket.getaddrinfo is first
    assert getattr(first, "_mtd_original", None) is not first

    captured = []

    def spy(host, port, family=0, type=0, proto=0, flags=0):
        captured.append(family)
        return []

    monkeypatch.setattr(net_egress, "_ORIGINAL_GETADDRINFO", spy)
    socket.getaddrinfo("example.com", 443, socket.AF_UNSPEC)
    assert captured == [socket.AF_INET]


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


def test_curl_session_defaults_to_ipv4_and_preserves_explicit_policy(monkeypatch):
    curl_opt, base_session = _fake_curl_modules(monkeypatch)

    net_egress._install_curl_ipv4()

    defaults = base_session()
    assert defaults.curl_options == {curl_opt.IPRESOLVE: 1}

    extra = base_session(curl_options={"TIMEOUT": 5})
    assert extra.curl_options == {"TIMEOUT": 5, curl_opt.IPRESOLVE: 1}

    explicit = base_session(curl_options={curl_opt.IPRESOLVE: 6})
    assert explicit.curl_options[curl_opt.IPRESOLVE] == 6
    assert net_egress._CURL_INSTALLED is True


def test_curl_install_is_idempotent(monkeypatch):
    _, base_session = _fake_curl_modules(monkeypatch)

    net_egress._install_curl_ipv4()
    first = base_session.__init__
    net_egress._CURL_INSTALLED = False
    net_egress._install_curl_ipv4()

    assert base_session.__init__ is first


def test_curl_install_skips_when_curl_cffi_is_unavailable(monkeypatch):
    monkeypatch.setitem(sys.modules, "curl_cffi", None)

    net_egress._install_curl_ipv4()

    assert net_egress._CURL_INSTALLED is False
