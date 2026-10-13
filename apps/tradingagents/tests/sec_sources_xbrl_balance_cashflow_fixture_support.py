from __future__ import annotations


def build_sec_xbrl_balance_cashflow_facts_payload() -> dict:
    return {
        "facts": {
            "us-gaap": {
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
                "Assets": {
                    "units": {
                        "USD": [
                            {
                                "accn": "0000320193-26-000001",
                                "form": "10-Q",
                                "filed": "2026-02-01",
                                "fy": 2026,
                                "fp": "Q1",
                                "end": "2025-12-31",
                                "val": 366800000000,
                            }
                        ]
                    }
                },
                "Liabilities": {
                    "units": {
                        "USD": [
                            {
                                "accn": "0000320193-26-000001",
                                "form": "10-Q",
                                "filed": "2026-02-01",
                                "fy": 2026,
                                "fp": "Q1",
                                "end": "2025-12-31",
                                "val": 289400000000,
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
        }
    }
