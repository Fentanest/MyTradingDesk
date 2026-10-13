from __future__ import annotations

from service.providers import kr as kr_provider


def install_kr_bundle_official_reference_capture_fakes(
    monkeypatch, captured: dict[str, str]
) -> None:
    monkeypatch.setattr(
        kr_provider,
        "get_company_overview_dart",
        lambda ticker, *args, **kwargs: captured.setdefault("overview", ticker) or "- overview",
    )
    monkeypatch.setattr(
        kr_provider,
        "get_listing_info_krx",
        lambda ticker, *args, **kwargs: captured.setdefault("listing", ticker) or "- listing",
    )
    monkeypatch.setattr(
        kr_provider,
        "get_financial_statement_details_dart",
        lambda ticker, *args, **kwargs: captured.setdefault("financials", ticker) or "- financials",
    )
