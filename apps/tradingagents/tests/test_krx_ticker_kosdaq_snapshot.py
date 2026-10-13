from __future__ import annotations

from tradingagents.dataflows import krx_openapi

from .krx_ticker_resolution_test_support import reset_krx_resolution_state


def test_resolve_korean_ticker_symbol_falls_back_to_kosdaq_snapshot(monkeypatch) -> None:
    reset_krx_resolution_state(monkeypatch)

    def fake_request(api_id_or_name: str, params=None):
        if api_id_or_name in {"stk_isu_base_info", "ksq_isu_base_info", "stk_bydd_trd"}:
            return {"ok": True, "payload": {"OutBlock_1": []}}
        if api_id_or_name == "ksq_bydd_trd":
            return {
                "ok": True,
                "payload": {"OutBlock_1": [{"ISU_SRT_CD": "091990", "ISU_ABBRV": "셀트리온헬스케어"}]},
            }
        return {"ok": False, "payload": None}

    monkeypatch.setattr(krx_openapi, "_request_krx", fake_request)

    assert krx_openapi.resolve_korean_ticker_symbol("091990", "2026-05-23") == "091990.KQ"
