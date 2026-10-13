from __future__ import annotations

from service.providers.adapters import kr_krx


def render_resolved_korean_ticker_symbol(monkeypatch) -> str:
    monkeypatch.setattr(
        kr_krx,
        "_request_krx",
        lambda *args, **kwargs: {
            "ok": True,
            "payload": {
                "OutBlock_1": [
                    {
                        "ISU_CD": "KR7005930003",
                        "ISU_SRT_CD": "005930",
                        "ISU_ABBRV": "삼성전자",
                    }
                ]
            },
        },
    )
    return kr_krx.resolve_korean_ticker_symbol("005930", "2026-05-23")
