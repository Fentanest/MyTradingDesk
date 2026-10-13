from __future__ import annotations


def base_state() -> dict[str, object]:
    return {
        "messages": [("human", "005930")],
        "company_of_interest": "005930",
        "trade_date": "2026-05-23",
        "asset_type": "stock",
        "market_profile": "kr",
        "context_bundle": {
            "overview": {"company_query": "삼성전자"},
            "analyst_blocks": {},
        },
    }
