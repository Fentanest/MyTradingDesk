from __future__ import annotations

from app_context_financial_statement_http_fetch_support import (
    fetch_financial_statement_response,
)


def fetch_financial_statement_payload(monkeypatch) -> dict:
    return fetch_financial_statement_response()
