from __future__ import annotations

from us_sec_xbrl_balance_cashflow_fixture_support import (
    build_sec_xbrl_balance_cashflow_facts_payload,
)
from us_sec_xbrl_revenue_fixture_support import build_sec_xbrl_revenue_facts_payload


def build_sec_xbrl_facts_payload() -> dict:
    payload = build_sec_xbrl_revenue_facts_payload()
    payload["facts"]["us-gaap"].update(
        build_sec_xbrl_balance_cashflow_facts_payload()["facts"]["us-gaap"]
    )
    return payload
