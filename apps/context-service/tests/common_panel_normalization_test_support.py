from __future__ import annotations

from service.providers.common import normalize_panel_contract


def normalize_financials_panel_with_existing_typed_meta():
    return normalize_panel_contract(
        {
            "kind": "financials",
            "title": "재무제표",
            "markdown": "### Snapshot\n- Revenue: 10",
            "sections": [],
            "meta": {
                "summary": "기존 요약",
                "highlights": ["기존 하이라이트"],
                "key_facts": [{"label": "Corporation Name", "value": "삼성전자"}],
                "statement_history_groups": [
                    {
                        "id": "income_annual",
                        "title": "손익계산서",
                        "periods": ["2024", "2025"],
                    }
                ],
                "statement_format": {
                    "unit_label": "백만원",
                    "current_period_label": "2025/03",
                },
                "company_profile": {
                    "name": "삼성전자",
                    "ticker": "005930.KS",
                },
            },
        }
    )
