from __future__ import annotations

from service.providers.adapters import kr_official


def render_financial_statement_details_dart(monkeypatch) -> str:
    monkeypatch.setenv("OPENDART_API_KEY", "dummy")
    monkeypatch.setattr(
        kr_official,
        "_find_latest_periodic_report",
        lambda *args, **kwargs: {
            "report_nm": "분기보고서",
            "rcept_dt": "20260515",
            "rcept_no": "12345",
        },
    )
    monkeypatch.setattr(
        kr_official,
        "_resolve_corp_meta",
        lambda *args, **kwargs: {"corp_code": "00126380"},
    )
    monkeypatch.setattr(
        kr_official,
        "_request_json",
        lambda *args, **kwargs: {
            "list": [
                {
                    "rcept_no": "12345",
                    "sj_nm": "재무상태표",
                    "account_nm": "자산총계",
                    "thstrm_amount": "1000",
                    "frmtrm_amount": "900",
                    "account_detail": "",
                },
                {
                    "rcept_no": "12345",
                    "sj_nm": "손익계산서",
                    "account_nm": "매출액",
                    "thstrm_amount": "500",
                    "frmtrm_amount": "450",
                    "account_detail": "",
                },
            ]
        },
    )
    return kr_official.get_financial_statement_details_dart("005930.KS", "2026-05-23")
