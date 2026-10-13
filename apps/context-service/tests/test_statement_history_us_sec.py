from __future__ import annotations

import pandas as pd

from service.providers.adapters import statement_history_us_sec as sec_history


def _fact(val, *, start=None, end="2026-03-31", frame=None, segment=False):
    row = {
        "val": val,
        "end": end,
        "filed": "2026-05-01",
        "form": "10-Q",
        "accn": "0001",
    }
    if start:
        row["start"] = start
    if frame:
        row["frame"] = frame
    if segment:
        row["segment"] = {"dimension": "us-gaap:ProductOrServiceAxis"}
    return row


def _payload(*, gross_profit=40):
    duration = {"start": "2026-01-01", "frame": "CY2026Q1"}
    concepts = {
        "RevenueFromContractWithCustomerExcludingAssessedTax": [_fact(100, **duration), _fact(999, segment=True, **duration)],
        "CostOfGoodsAndServicesSold": [_fact(60, **duration)],
        "GrossProfit": [_fact(gross_profit, **duration)],
        "Assets": [_fact(100, frame="CY2026Q1I")],
        "Liabilities": [_fact(60, frame="CY2026Q1I")],
        "StockholdersEquity": [_fact(40, frame="CY2026Q1I")],
        "NetCashProvidedByUsedInOperatingActivities": [_fact(30, **duration)],
        "NetCashProvidedByUsedInInvestingActivities": [_fact(-10, **duration)],
        "NetCashProvidedByUsedInFinancingActivities": [_fact(-5, **duration)],
        "EffectOfExchangeRateOnCashAndCashEquivalents": [_fact(1, **duration)],
        "CashCashEquivalentsRestrictedCashAndRestrictedCashEquivalentsPeriodIncreaseDecreaseIncludingExchangeRateEffect": [_fact(16, **duration)],
    }
    return {
        "facts": {
            "us-gaap": {
                concept: {"units": {"USD": rows}}
                for concept, rows in concepts.items()
            }
        }
    }


def test_sec_companyfacts_mapping_rejects_dimensions_and_keeps_identity_valid_period():
    frames = sec_history._build_frames(_payload(), "quarterly", "2026-12-31")
    period = pd.Timestamp("2026-03-31")

    assert frames["income"].at["Total Revenue", period] == 100
    assert frames["income"].at["Gross Profit", period] == 40
    assert frames["balance"].at["Total Assets", period] == 100
    assert frames["cashflow"].at["Changes In Cash", period] == 16
    assert frames["income"].attrs["canonical_source"] == "SEC companyfacts"
    assert frames["income"].attrs["identity_failures"] == {}


def test_sec_companyfacts_identity_failure_empties_period_and_records_reason():
    frames = sec_history._build_frames(_payload(gross_profit=50), "quarterly", "2026-12-31")
    period = pd.Timestamp("2026-03-31")

    assert frames["income"][period].isna().all()
    assert frames["balance"][period].isna().all()
    failures = frames["income"].attrs["identity_failures"]["2026-03-31"]
    assert "revenue - cost_of_revenue != gross_profit" in failures


def test_finnhub_as_reported_is_diagnostic_only_and_preserves_accepted_date(monkeypatch):
    payload = _payload()
    monkeypatch.setattr(sec_history, "_resolve_company_meta", lambda ticker: {"cik": "0000000001"})
    monkeypatch.setattr(sec_history, "_request_companyfacts", lambda cik: payload)

    def fake_finnhub(path, params):
        assert path == "/stock/financials-reported"
        return {
            "data": [
                {
                    "accessNumber": "0001",
                    "filedDate": "2026-05-01 00:00:00",
                    "acceptedDate": "2026-05-01 16:05:00",
                    "report": {
                        "ic": {"RevenueFromContractWithCustomerExcludingAssessedTax": 101},
                        "bs": {"Assets": 100},
                        "cf": {},
                    },
                }
            ]
        }

    monkeypatch.setattr(sec_history, "_finnhub_get", fake_finnhub)
    _annual, quarterly = sec_history.get_us_sec_dataframes("AAPL", "2026-12-31")
    diagnostic = quarterly["income"].attrs["finnhub_as_reported"]

    assert quarterly["income"].at["Total Revenue", pd.Timestamp("2026-03-31")] == 100
    assert diagnostic["accepted_date"] == "2026-05-01 16:05:00"
    assert diagnostic["note"] == "auxiliary only; values never overwrite SEC companyfacts"
