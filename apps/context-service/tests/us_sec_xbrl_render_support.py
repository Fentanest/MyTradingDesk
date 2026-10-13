from __future__ import annotations

from service.providers.adapters import us_sec
from us_sec_xbrl_request_support import install_sec_xbrl_request_fakes


def render_sec_xbrl_details(monkeypatch) -> str:
    install_sec_xbrl_request_fakes(monkeypatch)
    return us_sec.get_financial_statement_details_sec("AAPL", "2026-02-15")
