from __future__ import annotations

from kr_microstructure_derivatives_request_support import install_derivatives_request_fakes
from service.providers.adapters import kr_krx


def render_derivatives_daily_snapshot(monkeypatch) -> str:
    install_derivatives_request_fakes(monkeypatch)
    return kr_krx.get_derivatives_daily_snapshot_krx("005930.KS", "2026-05-23")
