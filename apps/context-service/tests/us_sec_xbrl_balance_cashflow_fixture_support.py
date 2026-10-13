from __future__ import annotations

from us_sec_xbrl_balance_fixture_support import build_sec_xbrl_balance_facts_payload
from us_sec_xbrl_cashflow_fixture_support import build_sec_xbrl_cashflow_facts_payload

def build_sec_xbrl_balance_cashflow_facts_payload() -> dict:
    return {
        "facts": {
            "us-gaap": {
                **build_sec_xbrl_balance_facts_payload(),
                **build_sec_xbrl_cashflow_facts_payload(),
            },
        }
    }
