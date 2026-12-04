from __future__ import annotations

import pandas as pd
import pytest

from service.providers.adapters import statement_history_us_sec as sec_history
from service.providers.adapters.disclosure_ratios import calculate_disclosure_ratios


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
    monkeypatch.setattr(sec_history, "_resolve_company_meta", lambda ticker, **kwargs: {"cik": "0000000001"})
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


def _annual_fact(value, *, revised=False, stock=False, filing=None):
    fact = {
        "val": value,
        "end": "2024-12-31",
        "filed": "2025-05-10" if revised else "2025-03-12",
        "form": filing or ("10-K/A" if revised else "10-K"),
        "accn": "B" if revised else "A",
    }
    if not stock:
        fact["start"] = "2024-01-01"
    return fact


def _annual_payload(**concepts):
    return {"facts": {"us-gaap": {key: {"units": {"USD": rows}} for key, rows in concepts.items()}}}


@pytest.mark.parametrize("original_tag", ["RevenueFromContractWithCustomerExcludingAssessedTax", "CostOfRevenue"])
def test_annual_disclosure_and_trend_share_first_filing_and_revised_tag(original_tag):
    concepts = {
        original_tag: [_annual_fact(100)],
        "Revenues": [_annual_fact(120, revised=True)],
        "OperatingIncomeLoss": [_annual_fact(24, revised=True)],
        "NetIncomeLoss": [_annual_fact(12, revised=True)],
    }
    if original_tag != "CostOfRevenue":
        concepts["Assets"] = [_annual_fact(100, stock=True)]
    payload = _annual_payload(**concepts)
    cutoff = "2025-03-20"
    frames = sec_history._build_frames(payload, "annual", cutoff)
    observations = frames["income"].attrs["disclosure_observations"]
    assert observations == sec_history._disclosure_observations(payload, cutoff)
    assert frames["income"].at["Total Revenue", pd.Timestamp("2024-12-31")] == 120
    assert (observations["2024-12-31"]["revenue"]["value"], observations["2024-12-31"]["revenue"]["report_id"]) == (120, "B")
    ratios = {row["label"]: row["values"][0] for row in calculate_disclosure_ratios(observations)["rows"]}
    assert ratios["영업이익률"] == 20
    assert ratios["ROA"] is None  # Net income and assets are from different accessions.


def test_annual_and_quarterly_balance_share_later_quarterly_comparative():
    revised = {**_annual_fact(120, revised=True, stock=True, filing="10-Q"), "frame": "CY2024Q4I"}
    payload = _annual_payload(Assets=[_annual_fact(100, stock=True), revised])
    cutoff = "2025-03-20"
    annual = sec_history._build_frames(payload, "annual", cutoff)
    quarterly = sec_history._build_frames(payload, "quarterly", cutoff)
    period = pd.Timestamp("2024-12-31")
    assert annual["balance"].at["Total Assets", period] == quarterly["balance"].at["Total Assets", period] == 120
    observation = annual["income"].attrs["disclosure_observations"]["2024-12-31"]["assets"]
    assert (observation["value"], observation["report_id"]) == (120, "B")
    assert sec_history._build_frames(_annual_payload(Assets=[revised]), "annual", "2025-05-11")["balance"].empty
