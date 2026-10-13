from __future__ import annotations

from kr_microstructure_derivatives_payload_support import build_derivatives_daily_payloads
from service.providers.adapters import kr_krx


def install_derivatives_request_fakes(monkeypatch) -> None:
    payloads = build_derivatives_daily_payloads()

    def fake_request(api_id, params=None, **kwargs):
        del params, kwargs
        try:
            return payloads[api_id]
        except KeyError as exc:
            raise AssertionError(f"unexpected api {api_id}") from exc

    monkeypatch.setattr(kr_krx, "_request_krx", fake_request)
