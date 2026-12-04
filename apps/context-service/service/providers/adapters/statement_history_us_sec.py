"""미장 재무 이력의 기준 원장: SEC companyfacts.

표준계정은 명시적인 후보 태그만 허용한다. 태그가 없거나 항등식 검증이 깨진 기간은
비워 두며, Yahoo/Finnhub 값으로 조용히 덮지 않는다.
"""

from __future__ import annotations

from datetime import date
from typing import Any

import pandas as pd

from ._clock import et_now
from .disclosure_ratios import ACCOUNTS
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

_DISCLOSURE_METRICS = {
    "revenue": ("income", "Total Revenue"),
    "operating_income": ("income", "Operating Income"),
    "net_income": ("income", "Net Income"),
    "gross_profit": ("income", "Gross Profit"),
    "assets": ("balance", "Total Assets"),
    "liabilities": ("balance", "Total Liabilities"),
    "equity": ("balance", "Stockholders Equity"),
    "current_assets": ("balance", "Current Assets"),
    "current_liabilities": ("balance", "Current Liabilities"),
    "inventory": ("balance", "Inventory"),
    "capital_surplus": ("balance", "Capital Surplus"),
    "retained_earnings": ("balance", "Retained Earnings"),
    "paid_capital": ("balance", "Paid Capital"),
}
_MetricVersions = dict[tuple[str, str], dict[str, list[dict[str, Any]]]]

_DURATION_KINDS = frozenset({"income", "cashflow"})
_ANNUAL_FORMS = frozenset({"10-K", "20-F", "40-F"})
_REPORT_FORMS = _ANNUAL_FORMS | {"10-Q"}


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
            return [{**item, "_unit": unit} for item in values if isinstance(item, dict)]
    for unit, values in units.items():
        if isinstance(values, list):
            return [{**item, "_unit": unit} for item in values if isinstance(item, dict)]
    return []


def _period_facts(facts: list[dict], kind: str | None, granularity: str):
    for fact in facts:
        if not isinstance(fact, dict):
            continue
        form = str(fact.get("form") or "").removesuffix("/A")
        if form not in _REPORT_FORMS or not _is_dimensionless(fact):
            continue
        end, filed = fact.get("end"), fact.get("filed")
        try:
            if date.fromisoformat(end).isoformat() != end or date.fromisoformat(filed).isoformat() != filed or filed < end:
                continue
        except (TypeError, ValueError):
            continue
        if kind in _DURATION_KINDS or (kind is None and fact.get("start") is not None):
            duration = _days(fact) or 0
            lower, upper = (330, 380) if granularity == "annual" else (70, 110)
            if not lower <= duration <= upper:
                continue
        elif fact.get("start"):
            continue
        yield fact


def _filing_rank(fact: dict) -> tuple[str, bool, str]:
    return fact["filed"], fact["form"].endswith("/A"), str(fact.get("accn") or "")


def _balance_tags() -> frozenset[str]:
    tags = {tag for group in _ACCOUNT_TAGS["balance"].values() for tag in group}
    tags.update(tag for key, (kind, _) in _DISCLOSURE_METRICS.items() if kind == "balance" for tag in ACCOUNTS[key][1])
    return frozenset(tags)


def _first_filed_dates(companyfacts: dict[str, Any], granularity: str) -> dict[str, str]:
    """First-filing evidence per period end.

    Duration facts (annual-length in annual forms) count from any concept; instant facts
    count only for displayed balance-sheet concepts, so cover-page dei facts or event dates
    (acquisition closings) can never mint a fake fiscal period end.
    """
    first_filed: dict[str, str] = {}
    annual = granularity == "annual"
    balance = _balance_tags()
    for taxonomy in (companyfacts.get("facts") or {}).values():
        if not isinstance(taxonomy, dict):
            continue
        for tag, concept in taxonomy.items():
            units = concept.get("units") if isinstance(concept, dict) else None
            if not isinstance(units, dict):
                continue
            for rows in units.values():
                if not isinstance(rows, list):
                    continue
                for fact in _period_facts(rows, None, granularity):
                    if annual and fact["form"].removesuffix("/A") not in _ANNUAL_FORMS:
                        continue
                    if fact.get("start") is None and tag not in balance:
                        continue
                    if _fact_value(fact) is not None:
                        end, filed = fact["end"], fact["filed"]
                        first_filed[end] = min(filed, first_filed.get(end, filed))
    return first_filed


def _eligible_versions(
    companyfacts: dict[str, Any], granularity: str, cutoff: str,
) -> tuple[_MetricVersions, set[str]]:
    metrics = {(kind, label): tags for kind, accounts in _ACCOUNT_TAGS.items() for label, tags in accounts.items()}
    metrics.update({metric: ACCOUNTS[key][1] for key, metric in _DISCLOSURE_METRICS.items()})
    first_filed = _first_filed_dates(companyfacts, granularity)
    candidates: _MetricVersions = {}
    for (kind, label), tags in metrics.items():
        by_end: dict[str, list[dict]] = {}
        for tag in tags:
            for fact in _period_facts(_facts_for_tag(companyfacts, tag), kind, granularity):
                if _fact_value(fact) is not None:
                    by_end.setdefault(fact["end"], []).append(fact)
        candidates[kind, label] = by_end

    # A later quarterly comparative can revise an annual period once an annual filing
    # has established it. A 10-Q alone cannot make the annual period eligible.
    candidate_ends = {end for by_end in candidates.values() for end in by_end}
    not_yet_filed = {end for end, filed in first_filed.items() if end in candidate_ends and end <= cutoff < filed}
    for by_end in candidates.values():
        for end in list(by_end):
            first = first_filed.get(end)
            if first and first <= cutoff:
                versions = [fact for fact in by_end[end] if fact["filed"] >= first]
                if versions:
                    by_end[end] = sorted(versions, key=_filing_rank, reverse=True)
                    continue
            del by_end[end]
    return candidates, not_yet_filed


def _build_frames(companyfacts: dict[str, Any], granularity: str, cutoff: str) -> dict[str, pd.DataFrame]:
    candidates, not_yet_filed = _eligible_versions(companyfacts, granularity, cutoff)
    corrected_periods = set()
    rows_by_kind: dict[str, dict] = {kind: {} for kind in _ACCOUNT_TAGS}
    for kind, accounts in _ACCOUNT_TAGS.items():
        for label in accounts:
            for end, versions in candidates[kind, label].items():
                latest = versions[0]
                value = _fact_value(latest)
                rows_by_kind[kind].setdefault(label, {})[end] = value
                if latest["form"].endswith("/A") or any(
                    prior["filed"] < latest["filed"] and _fact_value(prior) != value
                    for prior in versions[1:]
                ):
                    corrected_periods.add(end)

    frames = {}
    for kind, rows in rows_by_kind.items():
        frame = pd.DataFrame.from_dict(rows, orient="index") if rows else pd.DataFrame()
        if not frame.empty:
            frame.columns = [pd.Timestamp(column) for column in frame.columns]
            frame = frame.reindex(sorted(frame.columns), axis=1)
        frames[kind] = frame
    identity_failures = _invalidate_broken_periods(frames)
    for frame in frames.values():
        frame.attrs["canonical_source"] = "SEC companyfacts"
        frame.attrs["identity_failures"] = identity_failures
        frame.attrs["not_yet_filed"] = bool(not_yet_filed)
        frame.attrs["corrected"] = bool(corrected_periods - identity_failures.keys())
    if granularity == "annual":
        frames["income"].attrs["disclosure_observations"] = _observations_from_versions(candidates)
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


def _observations_from_versions(candidates: _MetricVersions) -> dict[str, dict[str, dict]]:
    """Use the same selected SEC fact as the trend. Ratios require USD and a filing ID."""
    observations: dict[str, dict[str, dict]] = {}
    for key, metric in _DISCLOSURE_METRICS.items():
        by_end = candidates[metric]
        for end, versions in by_end.items():
            fact = versions[0]
            accession = fact.get("accn")
            if fact["_unit"] != "USD" or not accession:
                continue
            context = {"currency": "USD", "basis": "연결", "accounting": "US GAAP", "source": "SEC", "report_id": accession, "report_kind": fact["form"], "period_kind": "annual"}
            observation = {**context, "value": _fact_value(fact), "start": fact.get("start"), "end": end, "period_id": end}
            previous = next((
                prior for prior_end in sorted(by_end, reverse=True) if prior_end < end
                for prior in by_end[prior_end] if prior.get("accn") == accession and prior["_unit"] == "USD"
            ), None)
            if previous:
                observation["previous"] = {**context, "value": _fact_value(previous), "start": previous.get("start"), "end": previous["end"], "period_id": previous["end"]}
            observations.setdefault(end, {})[key] = observation
    return observations


def _disclosure_observations(companyfacts: dict, cutoff: str) -> dict[str, dict[str, dict]]:
    candidates, _ = _eligible_versions(companyfacts, "annual", cutoff)
    return _observations_from_versions(candidates)


def get_us_sec_dataframes(
    ticker: str,
    curr_date: str | None = None,
) -> tuple[dict[str, pd.DataFrame], dict[str, pd.DataFrame]]:
    company = _resolve_company_meta(ticker, raise_on_failure=True)
    if not company:
        return {}, {}
    payload = _request_companyfacts(company["cik"])
    cutoff = curr_date or et_now().strftime("%Y-%m-%d")
    annual = _build_frames(payload, "annual", cutoff)
    quarterly = _build_frames(payload, "quarterly", cutoff)
    aux = {
        "annual": _finnhub_aux_diagnostics(ticker, payload, "annual", cutoff),
        "quarterly": _finnhub_aux_diagnostics(ticker, payload, "quarterly", cutoff),
    }
    for frame in annual.values():
        frame.attrs["finnhub_as_reported"] = aux["annual"]
    for frame in quarterly.values():
        frame.attrs["finnhub_as_reported"] = aux["quarterly"]
    return annual, quarterly
