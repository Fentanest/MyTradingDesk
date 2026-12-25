"""OpenDART helpers for Korea-listed equities.

The OpenDART API is the official disclosure interface operated by the
Financial Supervisory Service.  These helpers are optional: when the user
has not configured ``OPENDART_API_KEY``, the functions degrade gracefully
and return clear placeholder strings instead of raising.
"""

from __future__ import annotations

import json
import logging
import os
from datetime import datetime
from pathlib import Path

import requests
from mtd_shared.disclosure_notes import (
    extract_opendart_note_sections,
    looks_like_opendart_heading,
)
from mtd_shared.opendart_core import (
    OPENDART_NO_DATA_STATUS_CODES,
    OPENDART_PERIODIC_REPORT_NAMES,
    OPENDART_REPORT_CODE_BY_PREFIX,
    OPENDART_REPORT_HEAD_RE,
    OPENDART_REPORT_PERIOD_RE,
    base_report_name,
    collect_report_body_blocks,
    extract_document_xml_from_zip,
    extract_xml_document_blocks,
    extract_xml_regex_blocks,
    format_company_overview,
    format_financial_statement_details,
    format_normalized_insider_activity,
    format_periodic_report_body,
    format_prioritized_note_sections,
    format_recent_disclosures,
    parse_corp_codes_zip,
    periodic_lookup_window,
    report_business_year,
    report_code_from_name,
    select_relevant_paragraphs,
)

from tradingagents.credential_observability import record_credential_observation

from .config import get_config

logger = logging.getLogger(__name__)

_BASE_URL = "https://opendart.fss.or.kr/api"
_PERIODIC_REPORT_NAMES = OPENDART_PERIODIC_REPORT_NAMES
_REPORT_CODE_BY_PREFIX = OPENDART_REPORT_CODE_BY_PREFIX
_REPORT_PERIOD_RE = OPENDART_REPORT_PERIOD_RE
# report_nm may start with correction notes such as '[기재정정]'.
_REPORT_HEAD_RE = OPENDART_REPORT_HEAD_RE
_CORP_CODE_CACHE_REFRESH_DAYS = 1
_NO_DATA_STATUS_CODES = OPENDART_NO_DATA_STATUS_CODES


class OpenDartRequestError(RuntimeError):
    """OpenDART request failure without the credential-bearing request URL."""


def validate_opendart_credential() -> None:
    """Perform the fixed read-only corp-code request without caching payloads."""
    key = _api_key()
    if not key:
        raise OpenDartRequestError("OpenDART credential is not configured")
    response = _request_response(
        "corpCode.xml",
        {"crtfc_key": key},
        timeout_seconds=30,
    )
    if not response.content:
        raise OpenDartRequestError("OpenDART validation payload is empty")


def _api_key() -> str | None:
    key = os.environ.get("OPENDART_API_KEY", "").strip()
    return key or None


def _stock_code_from_ticker(ticker: str) -> str | None:
    base = (ticker or "").strip().upper().split(".", 1)[0]
    return base if len(base) == 6 and base.isdigit() else None


def _cache_path() -> Path:
    cache_dir = Path(get_config()["data_cache_dir"]) / "opendart"
    cache_dir.mkdir(parents=True, exist_ok=True)
    return cache_dir / "corp_codes.json"


def _is_cache_stale(path: Path, *, refresh_days: int = _CORP_CODE_CACHE_REFRESH_DAYS) -> bool:
    if not path.exists():
        return True
    try:
        modified = datetime.fromtimestamp(path.stat().st_mtime)
    except Exception:
        return True
    return (datetime.now() - modified).days >= refresh_days


def _load_cached_corp_codes() -> dict[str, dict]:
    path = _cache_path()
    if not path.exists():
        return {}
    try:
        return json.loads(path.read_text(encoding="utf-8"))
    except Exception:
        return {}


def _save_cached_corp_codes(data: dict[str, dict]) -> None:
    _cache_path().write_text(
        json.dumps(data, ensure_ascii=True),
        encoding="utf-8",
    )


def _redact_api_key(value: object, params: dict) -> str:
    message = str(value)
    key = str(params.get("crtfc_key") or "")
    return message.replace(key, "[REDACTED]") if key else message


def _request_response(
    path: str,
    params: dict,
    *,
    timeout_seconds: float,
) -> requests.Response:
    endpoint = f"/{path.lstrip('/')}"
    try:
        resp = requests.get(
            f"{_BASE_URL}{endpoint}",
            params=params,
            timeout=timeout_seconds,
        )
        resp.raise_for_status()
    except requests.RequestException as exc:
        result_class = "http_failure" if isinstance(exc, requests.HTTPError) else "transport_failure"
        record_credential_observation(
            "opendart-tradingagents", "business", result_class
        )
        # requests errors can contain the fully rendered URL, including crtfc_key.
        raise OpenDartRequestError(
            f"OpenDART request failed at {endpoint}: {type(exc).__name__}"
        ) from None
    record_credential_observation(
        "opendart-tradingagents", "business", "success"
    )
    return resp


def _request_json(path: str, params: dict, *, allow_no_data: bool = False) -> dict:
    endpoint = f"/{path.lstrip('/')}"
    resp = _request_response(path, params, timeout_seconds=15)
    try:
        payload = resp.json()
    except requests.RequestException as exc:
        record_credential_observation(
            "opendart-tradingagents", "business", "decode_failure"
        )
        raise OpenDartRequestError(
            f"OpenDART response decode failed at {endpoint}: {type(exc).__name__}"
        ) from None
    status = payload.get("status")
    if status and status != "000":
        if allow_no_data and status in _NO_DATA_STATUS_CODES:
            return payload
        record_credential_observation(
            "opendart-tradingagents", "business", "provider_failure"
        )
        message = _redact_api_key(
            payload.get("message", "unknown OpenDART error"),
            params,
        )
        raise ValueError(f"OpenDART error {status}: {message}")
    return payload


def _is_no_data_error(exc: Exception) -> bool:
    return isinstance(exc, ValueError) and any(
        f"OpenDART error {status}" in str(exc) for status in _NO_DATA_STATUS_CODES
    )


def _log_request_issue(message: str, ticker: str, exc: Exception) -> None:
    if _is_no_data_error(exc):
        logger.info("%s for %s: %s", message, ticker, exc)
    else:
        logger.warning("%s for %s: %s", message, ticker, exc)


def _ensure_corp_codes(*, force_refresh: bool = False) -> dict[str, dict]:
    path = _cache_path()
    cached = _load_cached_corp_codes()
    if cached and not force_refresh and not _is_cache_stale(path):
        return cached

    key = _api_key()
    if not key:
        return cached or {}

    try:
        resp = _request_response(
            "corpCode.xml",
            {"crtfc_key": key},
            timeout_seconds=30,
        )

        mapping = parse_corp_codes_zip(resp.content)

        if mapping:
            _save_cached_corp_codes(mapping)
            return mapping
    except Exception as exc:
        if cached:
            logger.warning(
                "OpenDART corp-code refresh failed; reusing cached mapping: %s",
                exc,
            )
            return cached
        logger.warning("OpenDART corp-code refresh failed without cache: %s", exc)
        return {}

    return cached or {}


def _resolve_corp_meta(ticker: str) -> dict | None:
    stock_code = _stock_code_from_ticker(ticker)
    if not stock_code:
        return None
    return _ensure_corp_codes().get(stock_code)


def get_company_overview_dart(
    ticker: str,
    curr_date: str | None = None,
) -> str:
    """Return official company overview text from OpenDART."""
    key = _api_key()
    if not key:
        return "<OpenDART unavailable: OPENDART_API_KEY not set>"

    corp_meta = _resolve_corp_meta(ticker)
    if not corp_meta:
        return f"<OpenDART unavailable: no corp code mapping found for {ticker}>"

    try:
        payload = _request_json(
            "company.json",
            {
                "crtfc_key": key,
                "corp_code": corp_meta["corp_code"],
            },
        )
    except Exception as exc:
        logger.warning("OpenDART company overview failed for %s: %s", ticker, exc)
        return f"<OpenDART company overview unavailable: {type(exc).__name__}>"

    return format_company_overview(ticker, payload)


def get_recent_disclosures_dart(
    ticker: str,
    start_date: str,
    end_date: str,
    *,
    limit: int = 20,
) -> str:
    """Return recent official OpenDART disclosures for a stock code."""
    key = _api_key()
    if not key:
        return "<OpenDART disclosures unavailable: OPENDART_API_KEY not set>"

    stock_code = _stock_code_from_ticker(ticker)
    if not stock_code:
        return f"<OpenDART disclosures unavailable: unsupported ticker format {ticker}>"

    try:
        payload = _request_json(
            "list.json",
            {
                "crtfc_key": key,
                "bgn_de": start_date.replace("-", ""),
                "end_de": end_date.replace("-", ""),
                "last_reprt_at": "Y",
                "page_count": min(limit, 100),
                "stock_code": stock_code,
            },
            allow_no_data=True,
        )
    except Exception as exc:
        _log_request_issue("OpenDART disclosures failed", ticker, exc)
        return f"<OpenDART disclosures unavailable: {type(exc).__name__}>"

    items = payload.get("list") or []
    if not items:
        return f"<no OpenDART disclosures found for {ticker} between {start_date} and {end_date}>"

    return format_recent_disclosures(ticker, start_date, end_date, items, limit=limit)


def _periodic_lookup_window(curr_date: str | None = None) -> tuple[str, str]:
    return periodic_lookup_window(curr_date)


def _find_latest_periodic_report(ticker: str, curr_date: str | None = None) -> dict | None:
    key = _api_key()
    if not key:
        return None
    corp_meta = _resolve_corp_meta(ticker)
    if not corp_meta:
        return None

    start_date, end_date = _periodic_lookup_window(curr_date)
    try:
        payload = _request_json(
            "list.json",
            {
                "crtfc_key": key,
                "bgn_de": start_date.replace("-", ""),
                "end_de": end_date.replace("-", ""),
                "last_reprt_at": "Y",
                "page_count": 100,
                "corp_code": corp_meta["corp_code"],
                "pblntf_ty": "A",
            },
            allow_no_data=True,
        )
    except Exception as exc:
        _log_request_issue("OpenDART periodic-report lookup failed", ticker, exc)
        # A failed lookup is not "no report"; callers report it as unavailable.
        raise OpenDartRequestError("periodic-report lookup failed") from None

    items = payload.get("list") or []
    periodic = [
        item
        for item in items
        if any(_base_report_name(item.get("report_nm") or "").startswith(prefix) for prefix in _PERIODIC_REPORT_NAMES)
    ]
    periodic.sort(key=lambda item: (item.get("rcept_dt") or "", item.get("rcept_no") or ""), reverse=True)
    return periodic[0] if periodic else None


def _base_report_name(report_name: str) -> str:
    return base_report_name(report_name)


def _report_code_from_name(report_name: str) -> str | None:
    return report_code_from_name(report_name)


def _report_business_year(report: dict) -> str:
    """Business year from '(YYYY.MM)'; annual reports are filed the next year."""
    return report_business_year(report, preserve_period_text=True)


def _latest_periodic_report_or_unavailable(ticker: str, curr_date: str | None, label: str) -> tuple[dict | None, str | None]:
    try:
        report = _find_latest_periodic_report(ticker, curr_date)
    except OpenDartRequestError:
        return None, f"<OpenDART {label} unavailable: periodic-report lookup failed for {ticker}>"
    if not report:
        return None, f"<OpenDART {label} unavailable: no recent periodic report found for {ticker}>"
    return report, None


def _download_document_xml(rcept_no: str) -> str:
    resp = _request_response(
        "document.xml",
        {"crtfc_key": _api_key(), "rcept_no": rcept_no},
        timeout_seconds=30,
    )
    return extract_document_xml_from_zip(resp.content)


def get_financial_statement_details_dart(
    ticker: str,
    curr_date: str | None = None,
    *,
    fs_div: str = "CFS",
    max_accounts: int = 50,
) -> str:
    key = _api_key()
    if not key:
        return "<OpenDART financial statements unavailable: OPENDART_API_KEY not set>"

    report, unavailable = _latest_periodic_report_or_unavailable(ticker, curr_date, "financial statements")
    if unavailable:
        return unavailable

    report_name = report.get("report_nm") or "Periodic report"
    reprt_code = _report_code_from_name(report_name)
    bsns_year = _report_business_year(report)
    if not reprt_code or not bsns_year:
        return f"<OpenDART financial statements unavailable: could not resolve report metadata for {ticker}>"

    try:
        payload = _request_json(
            "fnlttSinglAcntAll.json",
            {
                "crtfc_key": key,
                "corp_code": _resolve_corp_meta(ticker)["corp_code"],
                "bsns_year": bsns_year,
                "reprt_code": reprt_code,
                "fs_div": fs_div,
            },
        )
    except Exception as exc:
        logger.warning("OpenDART financial statements failed for %s: %s", ticker, exc)
        return f"<OpenDART financial statements unavailable: {type(exc).__name__}>"

    rows = payload.get("list") or []
    if not rows:
        return f"<no OpenDART financial statement rows found for {ticker}>"

    return format_financial_statement_details(
        ticker,
        report,
        rows,
        max_accounts=max_accounts,
    )


def get_recent_periodic_report_body_dart(
    ticker: str,
    curr_date: str | None = None,
    *,
    max_headings: int = 10,
    max_paragraphs: int = 12,
) -> str:
    key = _api_key()
    if not key:
        return "<OpenDART report body unavailable: OPENDART_API_KEY not set>"

    report, unavailable = _latest_periodic_report_or_unavailable(ticker, curr_date, "report body")
    if unavailable:
        return unavailable

    try:
        xml_text = _download_document_xml(report["rcept_no"])
    except Exception as exc:
        logger.warning("OpenDART report body download failed for %s: %s", ticker, exc)
        return f"<OpenDART report body unavailable: {type(exc).__name__}>"

    relevance_keywords = (
        "매출",
        "영업이익",
        "반도체",
        "디스플레이",
        "모바일",
        "재무",
        "현금흐름",
        "투자",
        "연구개발",
        "생산",
    )

    try:
        headings, paragraphs = collect_report_body_blocks(
            extract_xml_document_blocks(
                xml_text,
                max_heading_length=120,
                min_paragraph_length=30,
                max_paragraph_length=500,
            )
        )
    except Exception as exc:
        logger.info("OpenDART report body parse failed for %s: %s", ticker, exc)
        headings, paragraphs = collect_report_body_blocks(
            extract_xml_regex_blocks(
                xml_text,
                max_heading_length=120,
                min_paragraph_length=30,
                max_paragraph_length=500,
            )
        )

    selected_paragraphs = select_relevant_paragraphs(
        paragraphs,
        relevance_keywords,
        max_paragraphs,
    )
    return format_periodic_report_body(
        ticker,
        report,
        headings,
        selected_paragraphs,
        max_headings=max_headings,
        include_link=False,
    )


def get_normalized_insider_activity_dart(
    ticker: str,
    curr_date: str | None = None,
    *,
    max_items: int = 12,
) -> str:
    key = _api_key()
    if not key:
        return "<OpenDART insider activity unavailable: OPENDART_API_KEY not set>"

    corp_meta = _resolve_corp_meta(ticker)
    if not corp_meta:
        return f"<OpenDART insider activity unavailable: no corp code mapping found for {ticker}>"

    report, report_unavailable = _latest_periodic_report_or_unavailable(ticker, curr_date, "executive holdings")
    failed: list[str] = []
    executive_rows: list[dict] = []
    major_rows: list[dict] = []
    if report_unavailable:
        # Without the report, the business year and report code are unknown.
        failed.append(report_unavailable)
    else:
        try:
            executive_payload = _request_json(
                "elestock.json",
                {
                    "crtfc_key": key,
                    "corp_code": corp_meta["corp_code"],
                    "bsns_year": _report_business_year(report),
                    "reprt_code": _report_code_from_name(report.get("report_nm") or "") or "",
                },
                allow_no_data=True,
            )
            executive_rows = executive_payload.get("list") or []
        except Exception as exc:
            _log_request_issue("OpenDART executive holding fetch failed", ticker, exc)
            failed.append("<OpenDART executive holdings unavailable: request failed>")

    try:
        major_payload = _request_json(
            "majorstock.json",
            {
                "crtfc_key": key,
                "corp_code": corp_meta["corp_code"],
            },
            allow_no_data=True,
        )
        major_rows = major_payload.get("list") or []
    except Exception as exc:
        _log_request_issue("OpenDART major-stock holding fetch failed", ticker, exc)
        failed.append("<OpenDART major-shareholder holdings unavailable: request failed>")

    if failed and not executive_rows and not major_rows:
        return "\n".join(failed)
    if not executive_rows and not major_rows:
        return f"<no OpenDART insider/shareholding activity found for {ticker}>"

    return format_normalized_insider_activity(
        ticker,
        executive_rows,
        major_rows,
        max_items=max_items,
        delta_default="unknown",
        failed_lines=failed,
        blank_before_failed=False,
    )


def get_prioritized_note_sections_dart(
    ticker: str,
    curr_date: str | None = None,
    *,
    max_sections: int = 12,
    max_paragraphs: int = 18,
) -> str:
    key = _api_key()
    if not key:
        return "<OpenDART note-section analysis unavailable: OPENDART_API_KEY not set>"

    report, unavailable = _latest_periodic_report_or_unavailable(ticker, curr_date, "note-section analysis")
    if unavailable:
        return unavailable

    try:
        xml_text = _download_document_xml(report["rcept_no"])
    except Exception as exc:
        logger.warning("OpenDART note-section download failed for %s: %s", ticker, exc)
        return f"<OpenDART note-section analysis unavailable: {type(exc).__name__}>"

    try:
        ordered_blocks = list(
            extract_xml_document_blocks(
                xml_text,
                max_heading_length=160,
                min_paragraph_length=40,
                max_paragraph_length=1200,
                heading_predicate=looks_like_opendart_heading,
                dedupe=False,
            )
        )
    except Exception as exc:
        logger.info("OpenDART note-section parse fallback for %s: %s", ticker, exc)
        ordered_blocks = list(
            extract_xml_regex_blocks(
                xml_text,
                max_heading_length=160,
                min_paragraph_length=40,
                max_paragraph_length=1200,
                dedupe=False,
            )
        )

    sections = extract_opendart_note_sections(ordered_blocks)
    if not sections:
        return f"<OpenDART note-section analysis unavailable: no note-like sections detected for {ticker}>"
    return format_prioritized_note_sections(
        ticker,
        report,
        sections,
        max_sections=max_sections,
        max_paragraphs=max_paragraphs,
        include_link=False,
    )
