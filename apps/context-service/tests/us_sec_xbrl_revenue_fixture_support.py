from __future__ import annotations


def build_sec_xbrl_revenue_facts_payload() -> dict:
    return {
        "facts": {
            "us-gaap": {
                "Revenues": {
                    "units": {
                        "USD": [
                            {
                                "accn": "0000320193-26-000001",
                                "form": "10-Q",
                                "filed": "2026-02-01",
                                "fy": 2026,
                                "fp": "Q1",
                                "end": "2025-12-31",
                                "val": 124300000000,
                            },
                            {
                                "accn": "0000320193-25-000090",
                                "form": "10-Q",
                                "filed": "2025-11-01",
                                "fy": 2025,
                                "fp": "Q4",
                                "end": "2025-09-30",
                                "val": 119600000000,
                            },
                        ]
                    }
                }
            }
        }
    }
