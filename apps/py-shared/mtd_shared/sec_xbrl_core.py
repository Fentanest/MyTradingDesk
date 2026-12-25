"""Pure SEC XBRL fact selection, filing parsing, HTML blocks, and rendering.

Shared by context-service and TradingAgents SEC adapters. This module is
deterministic and side-effect free: HTTP transport, caching, rate state,
maintenance gating, and credential observation stay in the service adapters.
"""

from __future__ import annotations

import html
import re
from collections.abc import Callable, Iterable, Mapping, Sequence
from datetime import datetime
from typing import Any

from bs4 import BeautifulSoup

from .disclosure_notes import (
    SEC_FILING_PRIORITY_KEYWORDS,
    extract_sec_note_sections,
    is_sec_note_heading,
    is_sec_stop_heading,
    looks_like_sec_heading,
    score_sec_paragraph,
)

US_EXCHANGE_SUFFIXES = (".NS", ".BO", ".T", ".HK", ".L", ".TO", ".AX", ".KS", ".KQ")

SEC_STATEMENT_LINE_ITEMS = {
    "Income statement": [
        ("Revenue", ("RevenueFromContractWithCustomerExcludingAssessedTax", "RevenueFromContractWithCustomerIncludingAssessedTax", "SalesRevenueNet", "Revenues")),
        ("Cost of revenue", ("CostOfGoodsSold", "CostOfSales", "CostOfRevenue", "CostOfGoodsAndServicesSold")),
        ("Gross profit", ("GrossProfit",)),
        ("Research and development", ("ResearchAndDevelopmentExpense",)),
        ("Selling, general and administrative", ("SellingGeneralAndAdministrativeExpense",)),
        ("Operating expenses", ("OperatingExpenses",)),
        ("Operating income", ("OperatingIncomeLoss",)),
        ("Pre-tax income", ("IncomeBeforeTaxExpenseBenefit", "PretaxIncomeLoss")),
        ("Net income", ("NetIncomeLoss", "ProfitLoss")),
        ("Diluted EPS", ("EarningsPerShareDiluted",)),
    ],
    "Balance sheet": [
        ("Cash and equivalents", ("CashAndCashEquivalentsAtCarryingValue",)),
        ("Short-term investments", ("ShortTermInvestments", "AvailableForSaleSecuritiesCurrent", "MarketableSecuritiesCurrent")),
        ("Accounts receivable", ("AccountsReceivableNetCurrent",)),
        ("Inventory", ("InventoryNet",)),
        ("Current assets", ("AssetsCurrent",)),
        ("Property, plant and equipment", ("PropertyPlantAndEquipmentNet",)),
        ("Goodwill", ("Goodwill",)),
        ("Total assets", ("Assets",)),
        ("Accounts payable", ("AccountsPayableCurrent",)),
        ("Current liabilities", ("LiabilitiesCurrent",)),
        ("Long-term debt", ("LongTermDebtNoncurrent", "LongTermDebt")),
        ("Total liabilities", ("Liabilities",)),
        ("Stockholders' equity", ("StockholdersEquity", "StockholdersEquityIncludingPortionAttributableToNoncontrollingInterest")),
    ],
    "Cash flow statement": [
        ("Operating cash flow", ("NetCashProvidedByUsedInOperatingActivities", "NetCashProvidedByUsedInOperatingActivitiesContinuingOperations")),
        ("Capital expenditures", ("PaymentsToAcquirePropertyPlantAndEquipment", "CapitalExpendituresIncurredButNotYetPaid")),
        ("Investing cash flow", ("NetCashProvidedByUsedInInvestingActivities", "NetCashProvidedByUsedInInvestingActivitiesContinuingOperations")),
        ("Financing cash flow", ("NetCashProvidedByUsedInFinancingActivities", "NetCashProvidedByUsedInFinancingActivitiesContinuingOperations")),
        ("Depreciation and amortization", ("DepreciationDepletionAndAmortization", "Depreciation", "DepreciationAmortizationAndAccretionNet")),
        ("Dividends paid", ("PaymentsOfDividends", "Dividends")),
    ],
}


def parse_sec_date(raw: str) -> datetime | None:
    value = (raw or "").strip()
    if not value:
        return None
    for fmt in ("%Y-%m-%d", "%Y%m%d"):
        try:
            return datetime.strptime(value, fmt)
        except ValueError:
            continue
    return None


def normalize_us_ticker(
    ticker: str,
    *,
    exchange_suffixes: Sequence[str] = US_EXCHANGE_SUFFIXES,
) -> str:
    normalized = (ticker or "").strip().upper()
    if any(normalized.endswith(suffix) for suffix in exchange_suffixes):
        normalized = normalized.split(".", 1)[0]
    else:
        normalized = normalized.replace(".", "-")
    return normalized


def fiscal_period_rank(value: str) -> int:
    return {
        "FY": 5,
        "Q4": 4,
        "Q3": 3,
        "Q2": 2,
        "Q1": 1,
    }.get((value or "").strip().upper(), 0)


def companyfacts_rows(
    payload: Mapping[str, Any],
    concept_names: Iterable[str],
) -> list[dict[str, Any]]:
    facts = (payload or {}).get("facts") or {}
    taxonomies = [facts.get("us-gaap") or {}, facts.get("dei") or {}]
    rows: list[dict[str, Any]] = []
    for taxonomy_name, taxonomy in (("us-gaap", taxonomies[0]), ("dei", taxonomies[1])):
        if not isinstance(taxonomy, dict):
            continue
        for concept_name in concept_names:
            concept_payload = taxonomy.get(concept_name) or {}
            units = concept_payload.get("units") or {}
            if not isinstance(units, dict):
                continue
            for unit_name, entries in units.items():
                if not isinstance(entries, list):
                    continue
                for entry in entries:
                    if not isinstance(entry, dict):
                        continue
                    row = dict(entry)
                    row["_taxonomy"] = taxonomy_name
                    row["_concept"] = concept_name
                    row["_unit"] = str(unit_name)
                    rows.append(row)
    return rows


def fact_sort_key(
    row: Mapping[str, Any],
    *,
    parse_date: Callable[[str], datetime | None] = parse_sec_date,
    period_rank: Callable[[str], int] = fiscal_period_rank,
) -> tuple[Any, ...]:
    end_date = parse_date(str(row.get("end") or "")) or datetime.min
    filed_date = parse_date(str(row.get("filed") or "")) or datetime.min
    try:
        fiscal_year = int(row.get("fy") or 0)
    except Exception:
        fiscal_year = 0
    return (
        1 if not str(row.get("frame") or "").strip() else 0,
        fiscal_year,
        period_rank(str(row.get("fp") or "")),
        end_date,
        filed_date,
    )


def select_filing_fact_row(
    rows: Sequence[Mapping[str, Any]],
    filing: Mapping[str, Any],
    curr_date: str | None = None,
    *,
    parse_date: Callable[[str], datetime | None] = parse_sec_date,
    sort_key: Callable[[Mapping[str, Any]], tuple[Any, ...]] = fact_sort_key,
) -> Mapping[str, Any] | None:
    if not rows:
        return None

    target_accn = str(filing.get("accessionNumber") or "").strip()
    target_form = str(filing.get("form") or "").strip().upper()
    target_filed = str(filing.get("filingDate") or "").strip()
    cutoff = parse_date(curr_date) if curr_date else None

    eligible: list[Mapping[str, Any]] = []
    for row in rows:
        form = str(row.get("form") or "").strip().upper()
        if form not in {"10-Q", "10-K"}:
            continue
        filed_date = parse_date(str(row.get("filed") or ""))
        if cutoff and filed_date and filed_date > cutoff:
            continue
        eligible.append(row)

    exact_accn = [row for row in eligible if target_accn and str(row.get("accn") or "").strip() == target_accn]
    same_filed = [
        row
        for row in eligible
        if target_filed
        and str(row.get("filed") or "").strip() == target_filed
        and str(row.get("form") or "").strip().upper() == target_form
    ]
    same_form = [row for row in eligible if target_form and str(row.get("form") or "").strip().upper() == target_form]
    pool = exact_accn or same_filed or same_form or eligible
    if not pool:
        return None
    return sorted(pool, key=sort_key, reverse=True)[0]


def select_previous_fact_row(
    rows: Sequence[Mapping[str, Any]],
    current_row: Mapping[str, Any],
    *,
    parse_date: Callable[[str], datetime | None] = parse_sec_date,
    sort_key: Callable[[Mapping[str, Any]], tuple[Any, ...]] = fact_sort_key,
) -> Mapping[str, Any] | None:
    current_end = parse_date(str(current_row.get("end") or ""))
    current_filed = parse_date(str(current_row.get("filed") or ""))
    current_form = str(current_row.get("form") or "").strip().upper()
    current_unit = str(current_row.get("_unit") or "").strip()
    current_concept = str(current_row.get("_concept") or "").strip()

    candidates: list[Mapping[str, Any]] = []
    for row in rows:
        if row is current_row:
            continue
        if str(row.get("_concept") or "").strip() != current_concept:
            continue
        if str(row.get("_unit") or "").strip() != current_unit:
            continue
        form = str(row.get("form") or "").strip().upper()
        if form not in {"10-Q", "10-K"}:
            continue
        end_date = parse_date(str(row.get("end") or ""))
        filed_date = parse_date(str(row.get("filed") or ""))
        if current_end and end_date and end_date >= current_end:
            continue
        if current_filed and filed_date and filed_date >= current_filed:
            continue
        candidates.append(row)

    same_form = [row for row in candidates if str(row.get("form") or "").strip().upper() == current_form]
    pool = same_form or candidates
    if not pool:
        return None
    return sorted(pool, key=sort_key, reverse=True)[0]


def format_fact_value(value: Any, unit: str) -> str:
    try:
        numeric = float(value)
    except Exception:
        return str(value) if value not in (None, "") else "-"

    normalized_unit = (unit or "").strip().lower()
    if normalized_unit.startswith("usd"):
        if "/shares" in normalized_unit:
            return f"${numeric:,.2f}/share"
        if numeric.is_integer():
            return f"${int(numeric):,}"
        return f"${numeric:,.2f}"
    if normalized_unit == "shares":
        return f"{numeric:,.0f} shares"
    if numeric.is_integer():
        return f"{int(numeric):,} {unit}".strip()
    return f"{numeric:,.2f} {unit}".strip()


def parse_company_ticker_map(payload: Any) -> dict[str, dict[str, Any]]:
    mapping: dict[str, dict[str, Any]] = {}
    if (
        isinstance(payload, dict)
        and isinstance(payload.get("fields"), list)
        and isinstance(payload.get("data"), list)
    ):
        fields = [str(field).strip().lower() for field in payload["fields"]]
        try:
            cik_index = fields.index("cik")
            ticker_index = fields.index("ticker")
        except ValueError:
            return {}
        name_index = fields.index("name") if "name" in fields else None
        for row in payload["data"]:
            if not isinstance(row, list) or max(cik_index, ticker_index) >= len(row):
                continue
            ticker = str(row[ticker_index] or "").strip().upper()
            cik = str(row[cik_index] or "").strip()
            if not ticker or not cik.isdigit():
                continue
            title = (
                str(row[name_index] or "").strip()
                if name_index is not None and name_index < len(row)
                else ""
            )
            mapping[ticker] = {
                "ticker": ticker,
                "title": title or ticker,
                "cik": cik.zfill(10),
            }
        return mapping
    if isinstance(payload, dict):
        entries: Iterable[Any] = payload.values()
    elif isinstance(payload, list):
        entries = payload
    else:
        entries = ()
    for entry in entries:
        if not isinstance(entry, dict):
            continue
        ticker = str(entry.get("ticker") or "").strip().upper()
        cik = str(entry.get("cik_str") or "").strip()
        if not ticker or not cik:
            continue
        mapping[ticker] = {
            "ticker": ticker,
            "title": entry.get("title") or ticker,
            "cik": cik.zfill(10),
        }
    return mapping


def recent_filing_rows(submissions_payload: Mapping[str, Any]) -> list[dict[str, Any]]:
    recent = ((submissions_payload or {}).get("filings") or {}).get("recent") or {}
    if not recent:
        return []
    column_names = list(recent.keys())
    total = len(recent.get("accessionNumber") or [])
    rows: list[dict[str, Any]] = []
    for idx in range(total):
        row = {column: (recent.get(column) or [None] * total)[idx] for column in column_names}
        rows.append(row)
    return rows


def find_latest_filing(
    submissions_payload: Mapping[str, Any],
    form_prefixes: Iterable[str],
    company_meta: Mapping[str, Any],
    curr_date: str | None = None,
    *,
    parse_date: Callable[[str], datetime | None] = parse_sec_date,
) -> dict[str, Any] | None:
    prefixes = tuple(prefix.upper() for prefix in form_prefixes)
    cutoff = parse_date(curr_date) if curr_date else None

    candidates: list[dict[str, Any]] = []
    for row in recent_filing_rows(submissions_payload):
        form = str(row.get("form") or "").upper()
        if not form.startswith(prefixes):
            continue
        filing_date = parse_date(str(row.get("filingDate") or ""))
        if cutoff and filing_date and filing_date > cutoff:
            continue
        row["_company_meta"] = dict(company_meta)
        candidates.append(row)

    candidates.sort(
        key=lambda row: (
            row.get("filingDate") or "",
            row.get("acceptanceDateTime") or "",
            row.get("accessionNumber") or "",
        ),
        reverse=True,
    )
    return candidates[0] if candidates else None


def filing_document_path(filing_row: Mapping[str, Any]) -> str | None:
    company_meta = filing_row.get("_company_meta") or {}
    cik = str(company_meta.get("cik") or "").lstrip("0")
    accession = str(filing_row.get("accessionNumber") or "")
    primary_document = str(filing_row.get("primaryDocument") or "")
    if not cik or not accession or not primary_document:
        return None
    accession_no_dashes = accession.replace("-", "")
    return f"{cik}/{accession_no_dashes}/{primary_document}"


def clean_sec_text(text: str) -> str:
    normalized = html.unescape(text or "")
    normalized = re.sub(r"\s+", " ", normalized)
    return normalized.strip()


def ordered_blocks_from_html(
    html_text: str,
    *,
    parser: str = "html.parser",
    decompose_tags: Sequence[str] = ("script", "style", "noscript", "svg", "img", "table"),
    block_tags: Sequence[str] = ("h1", "h2", "h3", "h4", "h5", "h6", "b", "strong", "p", "li"),
    min_text_length: int = 30,
    max_heading_length: int | None = None,
    min_paragraph_length: int | None = None,
    max_paragraph_length: int | None = None,
    dedupe: bool = False,
    include_disclosure_markers: bool = True,
    uppercase_heading_only: bool = False,
    heading_predicate: Callable[[str, str], bool] | None = None,
    clean_text: Callable[[str], str] = clean_sec_text,
) -> list[dict[str, str]]:
    soup = BeautifulSoup(html_text, parser)
    for tag in soup(list(decompose_tags)):
        tag.decompose()

    blocks: list[dict[str, str]] = []
    seen: set[str] = set()
    for element in soup.find_all(list(block_tags)):
        text = clean_text(element.get_text(" ", strip=True))
        if not text or len(text) < min_text_length:
            continue
        if dedupe and text in seen:
            continue
        if heading_predicate is not None:
            is_heading = heading_predicate(text, element.name)
        else:
            is_heading = looks_like_sec_heading(
                text,
                element.name,
                include_disclosure_markers=include_disclosure_markers,
                uppercase_heading_only=uppercase_heading_only,
            )
        kind = "heading" if is_heading else "paragraph"
        if kind == "heading" and max_heading_length is not None and len(text) > max_heading_length:
            continue
        if kind == "paragraph":
            if min_paragraph_length is not None and len(text) < min_paragraph_length:
                continue
            if max_paragraph_length is not None and len(text) > max_paragraph_length:
                continue
        if dedupe:
            seen.add(text)
        blocks.append({"kind": kind, "text": text})
    return blocks


def format_filing_body_snapshot(
    ticker: str,
    filing: Mapping[str, Any],
    document_url: str,
    filing_html: str,
    *,
    max_headings: int = 12,
    max_paragraphs: int = 18,
    ordered_blocks_fn: Callable[[str], list[dict[str, str]]] = ordered_blocks_from_html,
    score_paragraph_fn: Callable[[str, str], int] = score_sec_paragraph,
) -> str:
    blocks = ordered_blocks_fn(filing_html)
    headings = [block["text"] for block in blocks if block["kind"] == "heading"][:max_headings]
    paragraphs = [block["text"] for block in blocks if block["kind"] == "paragraph"]
    scored = sorted(
        paragraphs,
        key=lambda text: (score_paragraph_fn(text), len(text)),
        reverse=True,
    )
    selected_paragraphs = scored[:max_paragraphs]

    lines = [
        f"## Official SEC filing body snapshot for {ticker}",
        f"- Form: {filing.get('form') or '?'}",
        f"- Filing date: {filing.get('filingDate') or '?'}",
        f"- Accession no: {filing.get('accessionNumber') or '?'}",
        f"- Source: {document_url}",
        "",
        "### Headings discovered",
    ]
    for heading in headings:
        lines.append(f"- {heading}")
    lines.append("")
    lines.append("### Prioritized body paragraphs")
    for paragraph in selected_paragraphs:
        lines.append(f"- {paragraph}")
    return "\n".join(lines).strip()


def format_note_section_analysis(
    ticker: str,
    filing: Mapping[str, Any],
    document_url: str,
    filing_html: str,
    *,
    max_sections: int = 12,
    max_paragraphs: int = 18,
    ordered_blocks_fn: Callable[[str], list[dict[str, str]]] = ordered_blocks_from_html,
    extract_note_sections_fn: Callable[[Sequence[Mapping[str, str]]], dict[str, list[str]]] = extract_sec_note_sections,
    score_paragraph_fn: Callable[[str, str], int] = score_sec_paragraph,
) -> str | None:
    sections = extract_note_sections_fn(ordered_blocks_fn(filing_html))
    if not sections:
        return None

    scored_rows: list[tuple[int, str, str]] = []
    for heading, paragraphs in sections.items():
        for paragraph in paragraphs:
            scored_rows.append((score_paragraph_fn(paragraph, heading), heading, paragraph))
    scored_rows.sort(key=lambda item: (item[0], len(item[2])), reverse=True)

    lines = [
        f"## Dedicated SEC 10-Q / 10-K note-section analysis for {ticker}",
        f"- Form: {filing.get('form') or '?'}",
        f"- Filing date: {filing.get('filingDate') or '?'}",
        f"- Accession no: {filing.get('accessionNumber') or '?'}",
        f"- Source: {document_url}",
        f"- Note sections identified: {len(sections)}",
        f"- Note paragraphs collected: {sum(len(value) for value in sections.values())}",
        "",
        "### Identified note headings",
    ]
    for heading in list(sections.keys())[:max_sections]:
        lines.append(f"- {heading}")
    lines.append("")
    lines.append("### Prioritized note paragraphs")
    for score, heading, paragraph in scored_rows[:max_paragraphs]:
        lines.append(f"- [score={score}] {heading}: {paragraph}")
    lines.append("")
    lines.append("### Section coverage map")
    for heading in list(sections.keys())[:max_sections]:
        lines.append(f"#### {heading}")
        for paragraph in sections[heading][:2]:
            lines.append(f"- {paragraph}")
        lines.append("")
    return "\n".join(lines).strip()


def format_financial_statement_details(
    ticker: str,
    company_meta: Mapping[str, Any],
    filing: Mapping[str, Any],
    companyfacts_payload: Mapping[str, Any],
    *,
    curr_date: str | None = None,
    max_lines_per_section: int = 12,
    source_url: str | None = None,
    statement_line_items: Mapping[str, Sequence[tuple[str, Sequence[str]]]] = SEC_STATEMENT_LINE_ITEMS,
    companyfacts_rows_fn: Callable[[Mapping[str, Any], Iterable[str]], list[dict[str, Any]]] = companyfacts_rows,
    select_filing_fact_row_fn: Callable[
        [Sequence[Mapping[str, Any]], Mapping[str, Any], str | None], Mapping[str, Any] | None
    ] = select_filing_fact_row,
    select_previous_fact_row_fn: Callable[
        [Sequence[Mapping[str, Any]], Mapping[str, Any]], Mapping[str, Any] | None
    ] = select_previous_fact_row,
    format_fact_value_fn: Callable[[Any, str], str] = format_fact_value,
) -> str | None:
    section_lines: dict[str, list[str]] = {}
    matched_count = 0

    for section_name, items in statement_line_items.items():
        rendered_rows: list[str] = []
        for label, concept_names in items:
            rows = companyfacts_rows_fn(companyfacts_payload, concept_names)
            current_row = select_filing_fact_row_fn(rows, filing, curr_date)
            if not current_row:
                continue
            previous_row = select_previous_fact_row_fn(rows, current_row)
            matched_count += 1

            current_value = format_fact_value_fn(
                current_row.get("val"),
                str(current_row.get("_unit") or ""),
            )
            current_end = current_row.get("end") or "?"
            concept_name = f"{current_row.get('_taxonomy')}:{current_row.get('_concept')}"
            line = f"- {label} = {current_value} (concept: {concept_name}, period end: {current_end}"
            if previous_row:
                previous_value = format_fact_value_fn(
                    previous_row.get("val"),
                    str(previous_row.get("_unit") or ""),
                )
                previous_end = previous_row.get("end") or "?"
                line += f", prev: {previous_value} @ {previous_end}"
            line += ")"
            rendered_rows.append(line)

        if rendered_rows:
            section_lines[section_name] = rendered_rows[:max_lines_per_section]

    if not section_lines:
        return None

    lines = [
        f"## Official SEC XBRL detailed financial statements for {ticker}",
        f"- Company: {company_meta.get('title') or ticker}",
        f"- Filing form: {filing.get('form') or '?'}",
        f"- Filing date: {filing.get('filingDate') or '?'}",
        f"- Accession no: {filing.get('accessionNumber') or '?'}",
        f"- Source: {source_url or ''}",
        f"- Matched line items: {matched_count}",
        "",
    ]
    for section_name, rendered_rows in section_lines.items():
        lines.append(f"### {section_name}")
        lines.extend(rendered_rows)
        lines.append("")
    return "\n".join(lines).strip()


__all__ = [
    "SEC_FILING_PRIORITY_KEYWORDS",
    "SEC_STATEMENT_LINE_ITEMS",
    "US_EXCHANGE_SUFFIXES",
    "clean_sec_text",
    "companyfacts_rows",
    "extract_sec_note_sections",
    "fact_sort_key",
    "filing_document_path",
    "find_latest_filing",
    "fiscal_period_rank",
    "format_fact_value",
    "format_filing_body_snapshot",
    "format_financial_statement_details",
    "format_note_section_analysis",
    "is_sec_note_heading",
    "is_sec_stop_heading",
    "looks_like_sec_heading",
    "normalize_us_ticker",
    "ordered_blocks_from_html",
    "parse_company_ticker_map",
    "parse_sec_date",
    "recent_filing_rows",
    "score_sec_paragraph",
    "select_filing_fact_row",
    "select_previous_fact_row",
]
