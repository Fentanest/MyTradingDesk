"""SEC helpers for US-listed equities.

These functions retain the offline SEC parsing/rendering compatibility surface.
Live SEC egress is owned exclusively by context-service, whose maintenance
lease and sent/skipped ledger can prove a single allowed probe. TradingAgents
must consume the pre-fetched context bundle; legacy explicit tools fail closed
instead of opening an uncoordinated second SEC connection.

The renderers focus on:

1. recent filing body extraction from the latest 10-Q/10-K/8-K
2. dedicated 10-Q / 10-K note-section identification
3. prioritized paragraph selection for long-form filing analysis
"""

from __future__ import annotations

from datetime import datetime
import html
import json
import logging
import os
from pathlib import Path
import re
from typing import Any, Dict, Iterable, List, Optional

from bs4 import BeautifulSoup

from .config import get_config


logger = logging.getLogger(__name__)

_SEC_COMPANY_TICKERS_URL = "https://www.sec.gov/files/company_tickers.json"
_SEC_SUBMISSIONS_URL = "https://data.sec.gov/submissions/CIK{cik}.json"
_SEC_COMPANYFACTS_URL = "https://data.sec.gov/api/xbrl/companyfacts/CIK{cik}.json"
_SEC_ARCHIVES_BASE = "https://www.sec.gov/Archives/edgar/data"
_SEC_CACHE_REFRESH_DAYS = 1
_SEC_USER_AGENT_ENV = "SEC_API_USER_AGENT"

_US_EXCHANGE_SUFFIXES = (".NS", ".BO", ".T", ".HK", ".L", ".TO", ".AX", ".KS", ".KQ")
_FILING_PRIORITY_KEYWORDS = (
    "revenue",
    "margin",
    "guidance",
    "demand",
    "inventory",
    "lease",
    "debt",
    "liquidity",
    "cash flow",
    "impairment",
    "restructuring",
    "contingenc",
    "litigation",
    "tax",
    "goodwill",
    "segment",
    "concentration",
    "related party",
    "share-based",
    "stock-based",
    "credit",
    "covenant",
    "capital expenditure",
    "backlog",
    "supply",
)


class SecDirectEgressDisabled(RuntimeError):
    """TradingAgents cannot contact SEC outside the context-service gate."""

_SEC_STATEMENT_LINE_ITEMS = {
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
        ("Long-term debt", ("LongTermDebtNoncurrent", "LongTermDebt",)),
        ("Total liabilities", ("Liabilities",)),
        ("Stockholders' equity", ("StockholdersEquity", "StockholdersEquityIncludingPortionAttributableToNoncontrollingInterest")),
    ],
    "Cash flow statement": [
        ("Operating cash flow", ("NetCashProvidedByUsedInOperatingActivities", "NetCashProvidedByUsedInOperatingActivitiesContinuingOperations")),
        ("Capital expenditures", ("PaymentsToAcquirePropertyPlantAndEquipment", "CapitalExpendituresIncurredButNotYetPaid")),
        ("Investing cash flow", ("NetCashProvidedByUsedInInvestingActivities", "NetCashProvidedByUsedInInvestingActivitiesContinuingOperations")),
        ("Financing cash flow", ("NetCashProvidedByUsedInFinancingActivities", "NetCashProvidedByUsedInFinancingActivitiesContinuingOperations")),
        ("Depreciation and amortization", ("DepreciationDepletionAndAmortization", "Depreciation", "DepreciationAmortizationAndAccretionNet")),
        ("Dividends paid", ("PaymentsOfDividends", "Dividends",)),
    ],
}


def _sec_headers() -> Dict[str, str]:
    user_agent = os.getenv(_SEC_USER_AGENT_ENV, "").strip() or (
        "TradingAgents/0.2.5 research support (codex-no-reply@example.com)"
    )
    return {
        "User-Agent": user_agent,
        "Accept-Encoding": "gzip, deflate",
        "Accept": "application/json, text/html;q=0.9, */*;q=0.8",
    }


def _cache_path() -> Path:
    cache_dir = Path(get_config()["data_cache_dir"]) / "sec"
    cache_dir.mkdir(parents=True, exist_ok=True)
    return cache_dir / "company_tickers.json"


def _is_cache_stale(path: Path, *, refresh_days: int = _SEC_CACHE_REFRESH_DAYS) -> bool:
    if not path.exists():
        return True
    try:
        modified = datetime.fromtimestamp(path.stat().st_mtime)
    except Exception:
        return True
    return (datetime.now() - modified).days >= refresh_days


def _load_cached_company_tickers() -> Dict[str, Dict[str, Any]]:
    path = _cache_path()
    if not path.exists():
        return {}
    try:
        return json.loads(path.read_text(encoding="utf-8"))
    except Exception:
        return {}


def _save_cached_company_tickers(data: Dict[str, Dict[str, Any]]) -> None:
    _cache_path().write_text(json.dumps(data, ensure_ascii=True), encoding="utf-8")


def _request_json(url: str) -> Dict[str, Any]:
    _ = url
    raise SecDirectEgressDisabled(
        "direct SEC egress is disabled; use the pre-fetched context-service bundle"
    )


def _request_text(url: str) -> str:
    _ = url
    raise SecDirectEgressDisabled(
        "direct SEC egress is disabled; use the pre-fetched context-service bundle"
    )


def _fiscal_period_rank(value: str) -> int:
    return {
        "FY": 5,
        "Q4": 4,
        "Q3": 3,
        "Q2": 2,
        "Q1": 1,
    }.get((value or "").strip().upper(), 0)


def _companyfacts_rows(
    payload: Dict[str, Any],
    concept_names: Iterable[str],
) -> List[Dict[str, Any]]:
    facts = (payload or {}).get("facts") or {}
    taxonomies = [facts.get("us-gaap") or {}, facts.get("dei") or {}]
    rows: List[Dict[str, Any]] = []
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


def _fact_sort_key(row: Dict[str, Any]) -> tuple[Any, ...]:
    end_date = _parse_date(str(row.get("end") or "")) or datetime.min
    filed_date = _parse_date(str(row.get("filed") or "")) or datetime.min
    try:
        fiscal_year = int(row.get("fy") or 0)
    except Exception:
        fiscal_year = 0
    return (
        1 if not str(row.get("frame") or "").strip() else 0,
        fiscal_year,
        _fiscal_period_rank(str(row.get("fp") or "")),
        end_date,
        filed_date,
    )


def _select_filing_fact_row(
    rows: List[Dict[str, Any]],
    filing: Dict[str, Any],
    curr_date: Optional[str] = None,
) -> Optional[Dict[str, Any]]:
    if not rows:
        return None

    target_accn = str(filing.get("accessionNumber") or "").strip()
    target_form = str(filing.get("form") or "").strip().upper()
    target_filed = str(filing.get("filingDate") or "").strip()
    cutoff = _parse_date(curr_date) if curr_date else None

    eligible: List[Dict[str, Any]] = []
    for row in rows:
        form = str(row.get("form") or "").strip().upper()
        if form not in {"10-Q", "10-K"}:
            continue
        filed_date = _parse_date(str(row.get("filed") or ""))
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
    return sorted(pool, key=_fact_sort_key, reverse=True)[0]


def _select_previous_fact_row(
    rows: List[Dict[str, Any]],
    current_row: Dict[str, Any],
) -> Optional[Dict[str, Any]]:
    current_end = _parse_date(str(current_row.get("end") or ""))
    current_filed = _parse_date(str(current_row.get("filed") or ""))
    current_form = str(current_row.get("form") or "").strip().upper()
    current_unit = str(current_row.get("_unit") or "").strip()
    current_concept = str(current_row.get("_concept") or "").strip()

    candidates: List[Dict[str, Any]] = []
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
        end_date = _parse_date(str(row.get("end") or ""))
        filed_date = _parse_date(str(row.get("filed") or ""))
        if current_end and end_date and end_date >= current_end:
            continue
        if current_filed and filed_date and filed_date >= current_filed:
            continue
        candidates.append(row)

    same_form = [row for row in candidates if str(row.get("form") or "").strip().upper() == current_form]
    pool = same_form or candidates
    if not pool:
        return None
    return sorted(pool, key=_fact_sort_key, reverse=True)[0]


def _format_fact_value(value: Any, unit: str) -> str:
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


def _ensure_company_ticker_map(*, force_refresh: bool = False) -> Dict[str, Dict[str, Any]]:
    path = _cache_path()
    cached = _load_cached_company_tickers()
    if cached and not force_refresh and not _is_cache_stale(path):
        return cached

    try:
        payload = _request_json(_SEC_COMPANY_TICKERS_URL)
    except Exception as exc:
        if cached:
            logger.warning("SEC ticker-map refresh failed; using cache: %s", exc)
            return cached
        logger.warning("SEC ticker-map refresh failed without cache: %s", exc)
        return {}

    mapping: Dict[str, Dict[str, Any]] = {}
    entries = payload.values() if isinstance(payload, dict) else payload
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

    if mapping:
        _save_cached_company_tickers(mapping)
    return mapping or cached


def _normalize_us_ticker(ticker: str) -> str:
    normalized = (ticker or "").strip().upper()
    if any(normalized.endswith(suffix) for suffix in _US_EXCHANGE_SUFFIXES):
        normalized = normalized.split(".", 1)[0]
    else:
        normalized = normalized.replace(".", "-")
    return normalized


def _resolve_company_meta(ticker: str) -> Optional[Dict[str, Any]]:
    return _ensure_company_ticker_map().get(_normalize_us_ticker(ticker))


def _recent_filing_rows(submissions_payload: Dict[str, Any]) -> List[Dict[str, Any]]:
    recent = ((submissions_payload or {}).get("filings") or {}).get("recent") or {}
    if not recent:
        return []
    column_names = list(recent.keys())
    total = len(recent.get("accessionNumber") or [])
    rows: List[Dict[str, Any]] = []
    for idx in range(total):
        row = {column: (recent.get(column) or [None] * total)[idx] for column in column_names}
        rows.append(row)
    return rows


def _parse_date(raw: str) -> Optional[datetime]:
    value = (raw or "").strip()
    if not value:
        return None
    for fmt in ("%Y-%m-%d", "%Y%m%d"):
        try:
            return datetime.strptime(value, fmt)
        except ValueError:
            continue
    return None


def _find_latest_filing(
    ticker: str,
    form_prefixes: Iterable[str],
    curr_date: Optional[str] = None,
) -> Optional[Dict[str, Any]]:
    company_meta = _resolve_company_meta(ticker)
    if not company_meta:
        return None

    try:
        payload = _request_json(_SEC_SUBMISSIONS_URL.format(cik=company_meta["cik"]))
    except Exception as exc:
        logger.warning("SEC submissions fetch failed for %s: %s", ticker, exc)
        return None

    prefixes = tuple(prefix.upper() for prefix in form_prefixes)
    cutoff = _parse_date(curr_date) if curr_date else None

    candidates: List[Dict[str, Any]] = []
    for row in _recent_filing_rows(payload):
        form = str(row.get("form") or "").upper()
        if not form.startswith(prefixes):
            continue
        filing_date = _parse_date(str(row.get("filingDate") or ""))
        if cutoff and filing_date and filing_date > cutoff:
            continue
        row["_company_meta"] = company_meta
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


def _filing_document_url(filing_row: Dict[str, Any]) -> Optional[str]:
    company_meta = filing_row.get("_company_meta") or {}
    cik = str(company_meta.get("cik") or "").lstrip("0")
    accession = str(filing_row.get("accessionNumber") or "")
    primary_document = str(filing_row.get("primaryDocument") or "")
    if not cik or not accession or not primary_document:
        return None
    accession_no_dashes = accession.replace("-", "")
    return f"{_SEC_ARCHIVES_BASE}/{cik}/{accession_no_dashes}/{primary_document}"


def _clean_text(text: str) -> str:
    normalized = html.unescape(text or "")
    normalized = re.sub(r"\s+", " ", normalized)
    return normalized.strip()


def _looks_like_heading(text: str, tag_name: str) -> bool:
    upper = text.upper()
    if tag_name in {"h1", "h2", "h3", "h4", "h5", "h6"}:
        return True
    if len(text) > 180:
        return False
    return any(
        [
            bool(re.match(r"^(ITEM|PART)\s+[0-9A-Z]", upper)),
            bool(re.match(r"^NOTE\s+[0-9A-Z]", upper)),
            "NOTES TO CONSOLIDATED" in upper,
            "MANAGEMENT'S DISCUSSION" in upper,
            upper == text and len(text) <= 120,
        ]
    )


def _ordered_blocks_from_html(html_text: str) -> List[Dict[str, str]]:
    soup = BeautifulSoup(html_text, "lxml")
    for tag in soup(["script", "style", "ix:header", "noscript"]):
        tag.decompose()

    blocks: List[Dict[str, str]] = []
    seen: set[str] = set()
    for element in soup.find_all(["h1", "h2", "h3", "h4", "h5", "h6", "p", "div", "td", "li"]):
        text = _clean_text(element.get_text(" ", strip=True))
        if not text or text in seen:
            continue
        kind = "heading" if _looks_like_heading(text, element.name) else "paragraph"
        if kind == "heading" and len(text) > 180:
            continue
        if kind == "paragraph" and not (40 <= len(text) <= 1800):
            continue
        seen.add(text)
        blocks.append({"kind": kind, "text": text})
    return blocks


def _is_note_heading(text: str) -> bool:
    upper = text.upper()
    note_specific = (
        "NOTES TO CONSOLIDATED" in upper
        or "NOTES TO UNAUDITED" in upper
        or bool(re.match(r"^NOTE\s+[0-9A-Z]", upper))
        or "FOOTNOTE" in upper
    )
    note_topics = (
        "ACCOUNTING POLIC" in upper
        or "REVENUE" in upper
        or "LEASE" in upper
        or "DEBT" in upper
        or "INVENTOR" in upper
        or "GOODWILL" in upper
        or "SEGMENT" in upper
        or "RELATED PARTY" in upper
        or "CONTINGENC" in upper
        or "LITIGATION" in upper
        or "FAIR VALUE" in upper
        or "INCOME TAX" in upper
        or "SHARE-BASED" in upper
        or "STOCK-BASED" in upper
        or "EARNINGS PER SHARE" in upper
    )
    return note_specific or note_topics


def _is_stop_heading(text: str) -> bool:
    upper = text.upper()
    return "SIGNATURES" in upper or "EXHIBIT" in upper


def _score_paragraph(text: str, heading: str = "") -> int:
    lower = f"{heading} {text}".lower()
    score = 0
    score += min(8, len(re.findall(r"\b\d[\d,.\-()%]*\b", text)))
    for keyword in _FILING_PRIORITY_KEYWORDS:
        if keyword in lower:
            score += 3
    if len(text) >= 180:
        score += 2
    if any(term in lower for term in ("material", "significant", "increase", "decrease", "risk", "uncertain")):
        score += 2
    return score


def _extract_note_sections(blocks: List[Dict[str, str]]) -> Dict[str, List[str]]:
    sections: Dict[str, List[str]] = {}
    notes_started = False
    current_heading: Optional[str] = None

    for block in blocks:
        text = block["text"]
        if block["kind"] == "heading":
            if _is_note_heading(text):
                notes_started = True
                current_heading = text
                sections.setdefault(current_heading, [])
                continue
            if notes_started:
                if _is_stop_heading(text):
                    break
                if len(text) <= 180:
                    current_heading = text
                    sections.setdefault(current_heading, [])
                    continue
        elif notes_started and current_heading and len(text) >= 60:
            sections[current_heading].append(text)

    if sections:
        return sections

    fallback_paragraphs = [
        block["text"]
        for block in blocks
        if block["kind"] == "paragraph" and _score_paragraph(block["text"]) >= 10
    ]
    if fallback_paragraphs:
        return {"Unlabeled filing note-like disclosures": fallback_paragraphs}
    return {}


def get_latest_sec_filing_body(
    ticker: str,
    curr_date: Optional[str] = None,
    *,
    form_types: Iterable[str] = ("10-Q", "10-K", "8-K"),
    max_headings: int = 12,
    max_paragraphs: int = 18,
) -> str:
    filing = _find_latest_filing(ticker, form_types, curr_date)
    if not filing:
        return f"<SEC filing body unavailable: no recent {'/'.join(form_types)} filing found for {ticker}>"

    document_url = _filing_document_url(filing)
    if not document_url:
        return f"<SEC filing body unavailable: could not build filing URL for {ticker}>"

    try:
        filing_html = _request_text(document_url)
    except Exception as exc:
        logger.warning("SEC filing body download failed for %s: %s", ticker, exc)
        return f"<SEC filing body unavailable: {type(exc).__name__}>"

    blocks = _ordered_blocks_from_html(filing_html)
    headings = [block["text"] for block in blocks if block["kind"] == "heading"][:max_headings]
    paragraphs = [block["text"] for block in blocks if block["kind"] == "paragraph"]
    scored = sorted(
        paragraphs,
        key=lambda text: (_score_paragraph(text), len(text)),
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


def get_latest_sec_10k_10q_note_sections(
    ticker: str,
    curr_date: Optional[str] = None,
    *,
    max_sections: int = 12,
    max_paragraphs: int = 18,
) -> str:
    filing = _find_latest_filing(ticker, ("10-Q", "10-K"), curr_date)
    if not filing:
        return f"<SEC note-section analysis unavailable: no recent 10-Q/10-K filing found for {ticker}>"

    document_url = _filing_document_url(filing)
    if not document_url:
        return f"<SEC note-section analysis unavailable: could not build filing URL for {ticker}>"

    try:
        filing_html = _request_text(document_url)
    except Exception as exc:
        logger.warning("SEC filing note download failed for %s: %s", ticker, exc)
        return f"<SEC note-section analysis unavailable: {type(exc).__name__}>"

    sections = _extract_note_sections(_ordered_blocks_from_html(filing_html))
    if not sections:
        return f"<SEC note-section analysis unavailable: no note-like sections detected in the latest filing for {ticker}>"

    scored_rows: List[tuple[int, str, str]] = []
    for heading, paragraphs in sections.items():
        for paragraph in paragraphs:
            scored_rows.append((_score_paragraph(paragraph, heading), heading, paragraph))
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


def get_financial_statement_details_sec(
    ticker: str,
    curr_date: Optional[str] = None,
    *,
    max_lines_per_section: int = 12,
) -> str:
    company_meta = _resolve_company_meta(ticker)
    if not company_meta:
        return f"<SEC XBRL financial statements unavailable: no company mapping found for {ticker}>"

    filing = _find_latest_filing(ticker, ("10-Q", "10-K"), curr_date)
    if not filing:
        return f"<SEC XBRL financial statements unavailable: no recent 10-Q/10-K filing found for {ticker}>"

    companyfacts_url = _SEC_COMPANYFACTS_URL.format(cik=company_meta["cik"])
    try:
        companyfacts_payload = _request_json(companyfacts_url)
    except Exception as exc:
        logger.warning("SEC companyfacts download failed for %s: %s", ticker, exc)
        return f"<SEC XBRL financial statements unavailable: {type(exc).__name__}>"

    section_lines: Dict[str, List[str]] = {}
    matched_count = 0

    for section_name, items in _SEC_STATEMENT_LINE_ITEMS.items():
        rendered_rows: List[str] = []
        for label, concept_names in items:
            rows = _companyfacts_rows(companyfacts_payload, concept_names)
            current_row = _select_filing_fact_row(rows, filing, curr_date)
            if not current_row:
                continue
            previous_row = _select_previous_fact_row(rows, current_row)
            matched_count += 1

            current_value = _format_fact_value(current_row.get("val"), str(current_row.get("_unit") or ""))
            current_end = current_row.get("end") or "?"
            concept_name = f"{current_row.get('_taxonomy')}:{current_row.get('_concept')}"
            line = f"- {label} = {current_value} (concept: {concept_name}, period end: {current_end}"
            if previous_row:
                previous_value = _format_fact_value(previous_row.get("val"), str(previous_row.get("_unit") or ""))
                previous_end = previous_row.get("end") or "?"
                line += f", prev: {previous_value} @ {previous_end}"
            line += ")"
            rendered_rows.append(line)

        if rendered_rows:
            section_lines[section_name] = rendered_rows[:max_lines_per_section]

    if not section_lines:
        return f"<SEC XBRL financial statements unavailable: no matched statement concepts found for {ticker}>"

    lines = [
        f"## Official SEC XBRL detailed financial statements for {ticker}",
        f"- Company: {company_meta.get('title') or ticker}",
        f"- Filing form: {filing.get('form') or '?'}",
        f"- Filing date: {filing.get('filingDate') or '?'}",
        f"- Accession no: {filing.get('accessionNumber') or '?'}",
        f"- Source: {companyfacts_url}",
        f"- Matched line items: {matched_count}",
        "",
    ]
    for section_name, rendered_rows in section_lines.items():
        lines.append(f"### {section_name}")
        lines.extend(rendered_rows)
        lines.append("")
    return "\n".join(lines).strip()
