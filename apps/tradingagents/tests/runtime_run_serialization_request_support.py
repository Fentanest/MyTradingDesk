from __future__ import annotations


def build_runtime_run_serialization_request():
    return {
        "ticker": "NVDA",
        "analysis_date": "2026-05-26",
        "provider_api_key": "secret-1",
        "opendart_api_key": "secret-2",
        "krx_openapi_key": "secret-3",
        "bok_ecos_api_key": "secret-4",
        "custom_flag": True,
    }
