from __future__ import annotations

from tradingagents.dataflows import krx_openapi

from .krx_ticker_resolution_test_support import reset_krx_resolution_state


def test_resolve_korean_ticker_symbol_prefers_kospi_listing_match(monkeypatch) -> None:
    reset_krx_resolution_state(monkeypatch)

    def fake_request(api_id_or_name: str, params=None):
        if api_id_or_name == "stk_isu_base_info":
            return {
                "ok": True,
                "payload": {"OutBlock_1": [{"ISU_SRT_CD": "005930", "ISU_ABBRV": "삼성전자"}]},
            }
        return {"ok": True, "payload": {"OutBlock_1": []}}

    monkeypatch.setattr(krx_openapi, "_request_krx", fake_request)

    assert krx_openapi.resolve_korean_ticker_symbol("005930", "2026-05-23") == "005930.KS"
