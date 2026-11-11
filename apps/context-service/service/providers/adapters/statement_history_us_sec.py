"""미장 재무 이력의 기준 원장: SEC companyfacts.

표준계정은 명시적인 후보 태그만 허용한다. 태그가 없거나 항등식 검증이 깨진 기간은
비워 두며, Yahoo/Finnhub 값으로 조용히 덮지 않는다.
"""

from __future__ import annotations

import re
from datetime import date
from typing import Any

import pandas as pd

from ._clock import et_now
from .disclosure_ratios import ACCOUNTS, STOCK_KEYS
from .us_finnhub import _get as _finnhub_get
from .us_sec import _request_companyfacts, _resolve_company_meta

_ACCOUNT_TAGS: dict[str, dict[str, tuple[str, ...]]] = {
    "income": {
        "Total Revenue": (
            "RevenueFromContractWithCustomerExcludingAssessedTax",
            "RevenueFromContractWithCustomerIncludingAssessedTax",
            "SalesRevenueNet",
            "Revenues",
        ),
        "Cost Of Revenue": (
            "CostOfGoodsAndServicesSold",
            "CostOfRevenue",
            "CostOfGoodsSold",
            "CostOfSales",
        ),
        "Gross Profit": ("GrossProfit",),
        "Operating Income": ("OperatingIncomeLoss",),
        "EBIT": ("OperatingIncomeLoss",),
        "Pretax Income": ("IncomeLossFromContinuingOperationsBeforeIncomeTaxesExtraordinaryItemsNoncontrollingInterest", "IncomeBeforeTaxExpenseBenefit", "PretaxIncomeLoss"),
        "Net Income": ("NetIncomeLoss", "ProfitLoss"),
        "Interest Expense": ("InterestExpenseNonOperating", "InterestAndDebtExpense"),
        "Research And Development": ("ResearchAndDevelopmentExpense",),
        "Selling General And Administration": ("SellingGeneralAndAdministrativeExpense",),
        "Earnings Per Share Diluted": ("EarningsPerShareDiluted",),
        "Earnings Per Share Basic": ("EarningsPerShareBasic",),
        "Diluted Average Shares": ("WeightedAverageNumberOfDilutedSharesOutstanding",),
        "Basic Average Shares": ("WeightedAverageNumberOfSharesOutstandingBasic",),
    },
    "balance": {
        "Cash And Cash Equivalents": ("CashAndCashEquivalentsAtCarryingValue",),
        "Short Term Investments": ("ShortTermInvestments", "MarketableSecuritiesCurrent", "AvailableForSaleSecuritiesCurrent"),
        "Accounts Receivable": ("AccountsReceivableNetCurrent", "AccountsNotesAndLoansReceivableNetCurrent"),
        "Inventory": ("InventoryNet",),
        "Current Assets": ("AssetsCurrent",),
        "Property Plant Equipment": ("PropertyPlantAndEquipmentNet",),
        "Goodwill": ("Goodwill",),
        "Intangible Assets": ("FiniteLivedIntangibleAssetsNet", "IndefiniteLivedIntangibleAssetsExcludingGoodwill"),
        "Total Assets": ("Assets",),
        "Accounts Payable": ("AccountsPayableCurrent",),
        "Current Liabilities": ("LiabilitiesCurrent",),
        "Current Debt": ("ShortTermBorrowings", "LongTermDebtCurrent"),
        "Long Term Debt": ("LongTermDebtNoncurrent", "LongTermDebt"),
        "Total Debt": ("LongTermDebtAndFinanceLeaseObligationsCurrent", "LongTermDebtAndFinanceLeaseObligations"),
        "Total Liabilities": ("Liabilities",),
        "Stockholders Equity": ("StockholdersEquity", "StockholdersEquityIncludingPortionAttributableToNoncontrollingInterest"),
        "Retained Earnings": ("RetainedEarningsAccumulatedDeficit",),
        "Common Stock": ("CommonStocksIncludingAdditionalPaidInCapital", "CommonStockValue"),
    },
    "cashflow": {
        "Operating Cash Flow": ("NetCashProvidedByUsedInOperatingActivities", "NetCashProvidedByUsedInOperatingActivitiesContinuingOperations"),
        "Investing Cash Flow": ("NetCashProvidedByUsedInInvestingActivities", "NetCashProvidedByUsedInInvestingActivitiesContinuingOperations"),
        "Financing Cash Flow": ("NetCashProvidedByUsedInFinancingActivities", "NetCashProvidedByUsedInFinancingActivitiesContinuingOperations"),
        "Capital Expenditure": ("PaymentsToAcquirePropertyPlantAndEquipment", "CapitalExpendituresIncurredButNotYetPaid"),
        "Changes In Cash": ("CashCashEquivalentsRestrictedCashAndRestrictedCashEquivalentsPeriodIncreaseDecreaseIncludingExchangeRateEffect", "CashAndCashEquivalentsPeriodIncreaseDecrease"),
        "Exchange Rate Effect": ("EffectOfExchangeRateOnCashCashEquivalentsRestrictedCashAndRestrictedCashEquivalents", "EffectOfExchangeRateOnCashAndCashEquivalents"),
        "Depreciation And Amortization": ("DepreciationDepletionAndAmortization", "DepreciationDepletionAndAmortizationPropertyPlantAndEquipment"),
        "Share Based Compensation": ("ShareBasedCompensation",),
        "Dividends Paid": ("PaymentsOfDividends", "PaymentsOfDividendsCommonStock"),
        "Stock Repurchases": ("PaymentsForRepurchaseOfCommonStock",),
        "Acquisitions": ("PaymentsToAcquireBusinessesNetOfCashAcquired",),
        "Debt Issuance": ("ProceedsFromIssuanceOfLongTermDebt",),
        "Debt Repayment": ("RepaymentsOfLongTermDebt",),
    },
}

_DURATION_KINDS = frozenset({"income", "cashflow"})
_QUARTER_FRAME = re.compile(r"^CY\d{4}Q[1-4]$")
_ANNUAL_FRAME = re.compile(r"^CY\d{4}$")


def _days(fact: dict[str, Any]) -> int | None:
    try:
        return (date.fromisoformat(str(fact["end"])) - date.fromisoformat(str(fact["start"]))).days
    except (KeyError, TypeError, ValueError):
        return None


def _is_dimensionless(fact: dict[str, Any]) -> bool:
    return not any(key in fact for key in ("segment", "dimensions", "dimension"))


def _fact_value(fact: dict[str, Any]) -> float | None:
    try:
        value = float(fact.get("val"))
    except (TypeError, ValueError):
        return None
    return value if pd.notna(value) else None


def _facts_for_tag(companyfacts: dict[str, Any], tag: str) -> list[dict[str, Any]]:
    concept = ((companyfacts.get("facts") or {}).get("us-gaap") or {}).get(tag) or {}
    units = concept.get("units") or {}
    preferred = ("USD", "shares", "USD/shares", "pure")
    for unit in preferred:
        values = units.get(unit)
        if isinstance(values, list):
            return [item for item in values if isinstance(item, dict)]
    for values in units.values():
        if isinstance(values, list):
            return [item for item in values if isinstance(item, dict)]
    return []


def _select_period_facts(
    facts: list[dict[str, Any]],
    *,
    statement_kind: str,
    granularity: str,
    cutoff: str,
) -> dict[str, float]:
    selected: dict[str, tuple[str, float]] = {}
    for fact in facts:
        if not _is_dimensionless(fact):
            continue
        filed = str(fact.get("filed") or "")
        if cutoff and filed and filed > cutoff:
            continue
        form = str(fact.get("form") or "")
        if form not in {"10-K", "10-Q", "20-F", "40-F"}:
            continue
        frame = str(fact.get("frame") or "")
        duration = _days(fact)
        if granularity == "annual":
            if statement_kind in _DURATION_KINDS and not (
                _ANNUAL_FRAME.match(frame) or (form in {"10-K", "20-F", "40-F"} and duration is not None and 330 <= duration <= 380)
            ):
                continue
            if statement_kind not in _DURATION_KINDS and form not in {"10-K", "20-F", "40-F"}:
                continue
        else:
            if statement_kind in _DURATION_KINDS and not (
                _QUARTER_FRAME.match(frame) and duration is not None and 70 <= duration <= 110
            ):
                continue
            if statement_kind not in _DURATION_KINDS and form not in {"10-Q", "10-K"}:
                continue
        end = str(fact.get("end") or "")
        value = _fact_value(fact)
        if not end or value is None:
            continue
        previous = selected.get(end)
        if previous is None or filed >= previous[0]:
            selected[end] = (filed, value)
    return {end: value for end, (_filed, value) in selected.items()}


def _metric_series(
    companyfacts: dict[str, Any],
    candidates: tuple[str, ...],
    *,
    statement_kind: str,
    granularity: str,
    cutoff: str,
) -> dict[str, float]:
    merged: dict[str, float] = {}
    for tag in candidates:
        selected = _select_period_facts(
            _facts_for_tag(companyfacts, tag),
            statement_kind=statement_kind,
            granularity=granularity,
            cutoff=cutoff,
        )
        for period, value in selected.items():
            merged.setdefault(period, value)
    return merged


def _build_frames(companyfacts: dict[str, Any], granularity: str, cutoff: str) -> dict[str, pd.DataFrame]:
    frames: dict[str, pd.DataFrame] = {}
    for statement_kind, accounts in _ACCOUNT_TAGS.items():
        rows: dict[str, dict[str, float]] = {}
        for label, candidates in accounts.items():
            values = _metric_series(
                companyfacts,
                candidates,
                statement_kind=statement_kind,
                granularity=granularity,
                cutoff=cutoff,
            )
            if values:
                rows[label] = values
        frame = pd.DataFrame.from_dict(rows, orient="index") if rows else pd.DataFrame()
        if not frame.empty:
            frame.columns = [pd.Timestamp(column) for column in frame.columns]
            frame = frame.reindex(sorted(frame.columns), axis=1)
        frames[statement_kind] = frame
    identity_failures = _invalidate_broken_periods(frames)
    for frame in frames.values():
        frame.attrs["canonical_source"] = "SEC companyfacts"
        frame.attrs["identity_failures"] = identity_failures
    return frames


def _relative_mismatch(left: float, right: float) -> float:
    return abs(left - right) / max(abs(left), abs(right), 1.0)


def _row_value(frames: dict[str, pd.DataFrame], kind: str, row: str, period: Any) -> float | None:
    frame = frames.get(kind, pd.DataFrame())
    if frame.empty or row not in frame.index or period not in frame.columns:
        return None
    value = frame.at[row, period]
    return None if pd.isna(value) else float(value)


def _invalidate_broken_periods(frames: dict[str, pd.DataFrame]) -> dict[str, list[str]]:
    invalid: dict[str, list[str]] = {}
    periods = sorted({column for frame in frames.values() for column in frame.columns})
    for period in periods:
        failures: list[str] = []
        assets = _row_value(frames, "balance", "Total Assets", period)
        liabilities = _row_value(frames, "balance", "Total Liabilities", period)
        equity = _row_value(frames, "balance", "Stockholders Equity", period)
        if None not in (assets, liabilities, equity):
            if _relative_mismatch(assets or 0, (liabilities or 0) + (equity or 0)) > 0.02:
                failures.append("assets != liabilities + equity")

        revenue = _row_value(frames, "income", "Total Revenue", period)
        cost = _row_value(frames, "income", "Cost Of Revenue", period)
        gross = _row_value(frames, "income", "Gross Profit", period)
        if None not in (revenue, cost, gross):
            if _relative_mismatch((revenue or 0) - (cost or 0), gross or 0) > 0.02:
                failures.append("revenue - cost_of_revenue != gross_profit")

        operating = _row_value(frames, "cashflow", "Operating Cash Flow", period)
        investing = _row_value(frames, "cashflow", "Investing Cash Flow", period)
        financing = _row_value(frames, "cashflow", "Financing Cash Flow", period)
        fx = _row_value(frames, "cashflow", "Exchange Rate Effect", period)
        cash_change = _row_value(frames, "cashflow", "Changes In Cash", period)
        if None not in (operating, investing, financing, cash_change):
            if _relative_mismatch(
                (operating or 0) + (investing or 0) + (financing or 0) + (fx or 0),
                cash_change or 0,
            ) > 0.03:
                failures.append("operating + investing + financing + fx != cash_change")

        if failures:
            invalid[pd.Timestamp(period).date().isoformat()] = failures
            for frame in frames.values():
                if period in frame.columns:
                    frame.loc[:, period] = float("nan")
    return invalid


def _report_concepts(report: Any) -> tuple[dict[str, Any], dict[str, str], dict[str, list[str]]]:
    values: dict[str, Any] = {}
    labels: dict[str, str] = {}
    sections: dict[str, list[str]] = {}
    if not isinstance(report, dict):
        return values, labels, sections
    for section in ("bs", "ic", "cf"):
        rows = report.get(section)
        concepts: list[str] = []
        if isinstance(rows, dict):
            for concept, value in rows.items():
                concepts.append(str(concept))
                values[str(concept)] = value
        elif isinstance(rows, list):
            for row in rows:
                if not isinstance(row, dict):
                    continue
                concept = str(row.get("concept") or "")
                if not concept:
                    continue
                concepts.append(concept)
                values[concept] = row.get("value") if "value" in row else row.get("val")
                if row.get("label"):
                    labels[concept] = str(row["label"])
        sections[section] = concepts
    return values, labels, sections


def _sec_accession_values(companyfacts: dict[str, Any], accession: str) -> dict[str, float]:
    resolved: dict[str, float] = {}
    taxonomy = ((companyfacts.get("facts") or {}).get("us-gaap") or {})
    for concept, payload in taxonomy.items():
        if not isinstance(payload, dict):
            continue
        for rows in (payload.get("units") or {}).values():
            if not isinstance(rows, list):
                continue
            matches = [row for row in rows if isinstance(row, dict) and str(row.get("accn") or "") == accession]
            if not matches:
                continue
            value = _fact_value(matches[-1])
            if value is not None:
                resolved[str(concept)] = value
                break
    return resolved


def _finnhub_aux_diagnostics(
    ticker: str,
    companyfacts: dict[str, Any],
    granularity: str,
    cutoff: str,
) -> dict[str, Any]:
    try:
        payload = _finnhub_get(
            "/stock/financials-reported",
            {"symbol": ticker.upper(), "freq": granularity, "to": cutoff},
        )
    except Exception as exc:
        return {"status": "unavailable", "reason": f"{type(exc).__name__}: {exc}"}
    reports = payload.get("data") if isinstance(payload, dict) else None
    eligible = [
        row
        for row in (reports or [])
        if isinstance(row, dict) and str(row.get("filedDate") or "")[:10] <= cutoff
    ]
    if not eligible:
        return {"status": "empty"}
    latest = max(eligible, key=lambda row: str(row.get("acceptedDate") or row.get("filedDate") or ""))
    values, labels, sections = _report_concepts(latest.get("report"))
    accession = str(latest.get("accessNumber") or "")
    sec_values = _sec_accession_values(companyfacts, accession) if accession else {}
    mismatches: list[dict[str, Any]] = []
    for concept in sorted(set(values) & set(sec_values)):
        try:
            finnhub_value = float(values[concept])
        except (TypeError, ValueError):
            continue
        sec_value = sec_values[concept]
        if _relative_mismatch(finnhub_value, sec_value) > 0.02:
            mismatches.append(
                {"concept": concept, "sec_value": sec_value, "finnhub_value": finnhub_value}
            )
    return {
        "status": "mismatch" if mismatches else "ok",
        "access_number": accession or None,
        "accepted_date": latest.get("acceptedDate"),
        "filed_date": latest.get("filedDate"),
        "company_labels": labels,
        "statement_sections": sections,
        "mismatches": mismatches,
        "note": "auxiliary only; values never overwrite SEC companyfacts",
    }


def _disclosure_observations(companyfacts: dict, cutoff: str) -> dict[str, dict[str, dict]]:
    """공시 원문의 기간과 USD 단위를 유지한다(다른 통화 태그와 혼합하지 않음)."""
    observations: dict[str, dict[str, dict]] = {}
    taxonomy = ((companyfacts.get("facts") or {}).get("us-gaap") or {})
    for key, (_, tags) in ACCOUNTS.items():
        for tag in tags:
            by_end: dict[str, dict] = {}
            for fact in ((taxonomy.get(tag) or {}).get("units") or {}).get("USD", []):
                if not _is_dimensionless(fact) or fact.get("form") != "10-K":
                    continue
                if not fact.get("filed") or fact["filed"] > cutoff:
                    continue
                if key not in STOCK_KEYS and not (330 <= (_days(fact) or 0) <= 380):
                    continue
                if key in STOCK_KEYS and fact.get("start"):
                    continue
                end = fact.get("end")
                if not end or end > cutoff:
                    continue
                if end not in by_end or fact["filed"] > by_end[end]["filed"]:
                    by_end[end] = fact
            for end, fact in by_end.items():
                context = {"currency": "USD", "basis": "연결", "accounting": "US GAAP", "source": "SEC", "report_id": fact.get("accn"), "report_kind": "10-K", "period_kind": "annual"}
                observation = {**context, "value": _fact_value(fact), "start": fact.get("start") if key not in STOCK_KEYS else None, "end": end, "period_id": end}
                previous = [prior for prior in ((taxonomy.get(tag) or {}).get("units") or {}).get("USD", []) if prior.get("accn") == fact.get("accn") and prior.get("end", "") < end and _is_dimensionless(prior) and prior.get("form") == "10-K" and prior.get("filed", "") <= cutoff and ((key in STOCK_KEYS and not prior.get("start")) or (key not in STOCK_KEYS and 330 <= (_days(prior) or 0) <= 380))]
                if previous:
                    prior = max(previous, key=lambda item: (item["end"], item.get("filed", "")))
                    observation["previous"] = {**context, "value": _fact_value(prior), "start": prior.get("start") if key not in STOCK_KEYS else None, "end": prior["end"], "period_id": prior["end"]}
                observations.setdefault(end, {}).setdefault(key, observation)
    return observations


def get_us_sec_dataframes(
    ticker: str,
    curr_date: str | None = None,
) -> tuple[dict[str, pd.DataFrame], dict[str, pd.DataFrame]]:
    company = _resolve_company_meta(ticker)
    if not company:
        return {}, {}
    payload = _request_companyfacts(company["cik"])
    cutoff = curr_date or et_now().strftime("%Y-%m-%d")
    annual = _build_frames(payload, "annual", cutoff)
    quarterly = _build_frames(payload, "quarterly", cutoff)
    annual["income"].attrs["disclosure_observations"] = _disclosure_observations(payload, cutoff)
    aux = {
        "annual": _finnhub_aux_diagnostics(ticker, payload, "annual", cutoff),
        "quarterly": _finnhub_aux_diagnostics(ticker, payload, "quarterly", cutoff),
    }
    for frame in annual.values():
        frame.attrs["finnhub_as_reported"] = aux["annual"]
    for frame in quarterly.values():
        frame.attrs["finnhub_as_reported"] = aux["quarterly"]
    return annual, quarterly
