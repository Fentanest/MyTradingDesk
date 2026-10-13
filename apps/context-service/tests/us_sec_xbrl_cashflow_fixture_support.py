from __future__ import annotations


def build_sec_xbrl_cashflow_facts_payload() -> dict:
    return {
        "OperatingIncomeLoss": {
            "units": {
                "USD": [
                    {
                        "accn": "0000320193-26-000001",
                        "form": "10-Q",
                        "filed": "2026-02-01",
                        "fy": 2026,
                        "fp": "Q1",
                        "end": "2025-12-31",
                        "val": 42800000000,
                    }
                ]
            }
        },
        "NetCashProvidedByUsedInOperatingActivities": {
            "units": {
                "USD": [
                    {
                        "accn": "0000320193-26-000001",
                        "form": "10-Q",
                        "filed": "2026-02-01",
                        "fy": 2026,
                        "fp": "Q1",
                        "end": "2025-12-31",
                        "val": 38900000000,
                    }
                ]
            }
        },
    }
