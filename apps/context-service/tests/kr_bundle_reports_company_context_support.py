from __future__ import annotations

from service.providers import kr as kr_provider


def install_kr_reports_company_context_fakes(monkeypatch) -> None:
    monkeypatch.setattr(kr_provider, "_resolve_company_query", lambda ticker: "삼성전자")
    monkeypatch.setattr(
        kr_provider,
        "get_company_overview_dart",
        lambda *args, **kwargs: (
            "### Company\n"
            "Corporation Name: 삼성전자(주)\n"
            "English Name: SAMSUNG ELECTRONICS CO,.LTD"
        ),
    )
