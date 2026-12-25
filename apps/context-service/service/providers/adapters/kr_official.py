"""Local OpenDART helpers for Korea-listed equities.

This adapter intentionally lives inside ``context-service`` so the official
Korean disclosure path can evolve without pulling TradingAgents internals
into the collector process.
"""

from __future__ import annotations

import json
import logging
import os
from datetime import datetime
from functools import lru_cache
from pathlib import Path
from threading import Event, Lock

import requests
from mtd_shared.disclosure_notes import extract_opendart_note_sections
from mtd_shared.opendart_core import (
    OPENDART_NO_DATA_STATUS_CODES,
    OPENDART_PERIODIC_REPORT_NAMES,
    OPENDART_REPORT_CODE_BY_PREFIX,
    OPENDART_REPORT_HEAD_RE,
    OPENDART_REPORT_PERIOD_RE,
    base_report_name,
    classify_opendart_note_blocks,
    clean_xml_fragment,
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
    latest_rows_until,
    latest_statement_correction,
    parse_corp_codes_zip,
    periodic_lookup_window,
    periodic_report_key,
    periodic_report_sort_key,
    report_business_year,
    report_code_from_name,
    select_relevant_paragraphs,
    statement_receipt,
    statement_rows,
)

from ...config import get_settings
from ...credential_observability import record_credential_observation
from ...storage import load_latest_bundle
from ._clock import kst_naive_now
from .dart_fiscal_periods import fiscal_context_from_text
from .kr_web_common import stock_code_from_ticker

logger = logging.getLogger(__name__)

_BASE_URL = "https://opendart.fss.or.kr/api"
_PERIODIC_REPORT_NAMES = OPENDART_PERIODIC_REPORT_NAMES
_REPORT_CODE_BY_PREFIX = OPENDART_REPORT_CODE_BY_PREFIX
_REPORT_PERIOD_RE = OPENDART_REPORT_PERIOD_RE
# list.json 의 report_nm 은 '공시구분+보고서명+기타정보'라 정정·첨부 머리말이 앞에 붙는다
# (공식 명세: '[기재정정] : 본 보고서명으로 이미 제출된 보고서의 기재내용이 변경되어 제출된 것임').
_REPORT_HEAD_RE = OPENDART_REPORT_HEAD_RE
_CORP_CODE_CACHE_REFRESH_DAYS = 1
_NO_DATA_STATUS_CODES = OPENDART_NO_DATA_STATUS_CODES
_REPORT_LOOKUP_LOCK = Lock()
_REPORT_LOOKUP_INFLIGHT: dict[tuple[str, str | None], Event] = {}
_DOCUMENT_XML_LOCK = Lock()
_DOCUMENT_XML_INFLIGHT: dict[str, Event] = {}


class OpenDartRequestError(RuntimeError):
    """OpenDART 요청 실패를 인증키가 없는 형태로 전달한다."""


class OpenDartUnavailable(OpenDartRequestError):
    """OpenDART 5xx or transport failure."""


class OpenDartIncompleteReportList(OpenDartRequestError):
    """The filing list cannot establish the full revision history."""


def is_source_outage(exc: Exception) -> bool:
    if isinstance(exc, requests.HTTPError):
        return exc.response is not None and 500 <= exc.response.status_code < 600
    return isinstance(exc, (OpenDartUnavailable, requests.ConnectionError, requests.Timeout, requests.exceptions.ChunkedEncodingError))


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


def _cache_path() -> Path:
    cache_dir = Path(get_settings().data_root) / "raw" / "opendart"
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
    _cache_path().write_text(json.dumps(data, ensure_ascii=True), encoding="utf-8")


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
        record_credential_observation("opendart-context", "business", result_class)
        # requests 예외는 crtfc_key가 든 최종 URL을 포함할 수 있다.
        error = OpenDartUnavailable if is_source_outage(exc) else OpenDartRequestError
        raise error(
            f"OpenDART request failed at {endpoint}: {type(exc).__name__}"
        ) from None
    record_credential_observation("opendart-context", "business", "success")
    return resp


def _request_json(
    path: str,
    params: dict,
    *,
    allow_no_data: bool = False,
    timeout_seconds: float = 15,
) -> dict:
    endpoint = f"/{path.lstrip('/')}"
    resp = _request_response(path, params, timeout_seconds=timeout_seconds)
    try:
        payload = resp.json()
    except requests.RequestException as exc:
        record_credential_observation("opendart-context", "business", "decode_failure")
        raise OpenDartRequestError(
            f"OpenDART response decode failed at {endpoint}: {type(exc).__name__}"
        ) from None
    status = payload.get("status")
    if status and status != "000":
        if allow_no_data and status in _NO_DATA_STATUS_CODES:
            return payload
        record_credential_observation("opendart-context", "business", "provider_failure")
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


def _ensure_corp_codes(*, force_refresh: bool = False, raise_on_failure: bool = False) -> dict[str, dict]:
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
            logger.warning("OpenDART corp-code refresh failed; reusing cached mapping: %s", exc)
            return cached
        if raise_on_failure:
            raise
        logger.warning("OpenDART corp-code refresh failed without cache: %s", exc)
        return {}

    return cached or {}


def _resolve_corp_meta(ticker: str) -> dict | None:
    stock_code = stock_code_from_ticker(ticker)
    if not stock_code:
        return None
    return _ensure_corp_codes().get(stock_code)


def _resolve_corp_meta_or_raise(ticker: str) -> dict | None:
    """``None`` = DART 에 없는 종목. 고유번호 매핑 자체를 못 받았으면(빈 매핑) 조회 실패로 올린다."""
    corp_meta = _resolve_corp_meta(ticker)
    stock_code = stock_code_from_ticker(ticker)
    if corp_meta is None and stock_code:
        mapping = _ensure_corp_codes(raise_on_failure=True)
        if not mapping:
            raise OpenDartRequestError("OpenDART corp-code mapping unavailable")
        return mapping.get(stock_code)
    return corp_meta


def get_company_overview_dart(ticker: str, curr_date: str | None = None) -> str:
    del curr_date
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


def get_industry_code_dart(ticker: str) -> str | None:
    """이 회사의 KSIC(한국표준산업분류) 업종 코드.

    KRX 종목기본정보의 `SECT_TP_NM` 은 유가증권 종목에서 비어 있어 업종을
    못 준다. 반면 DART `company.json` 은 `induty_code` 를 항상 싣는다
    (예: SK하이닉스 2612 -> 261 반도체 제조업). 지수 어댑터가 종목을 어느 KRX
    섹터 지수에 붙일지 정할 때 이 코드를 쓴다. corp code 매핑이 디스크 캐시라
    회사개요 태스크와 중복 호출돼도 비용이 거의 없다.
    """
    key = _api_key()
    if not key:
        return None
    corp_meta = _resolve_corp_meta(ticker)
    if not corp_meta:
        return None
    try:
        payload = _request_json(
            "company.json",
            {"crtfc_key": key, "corp_code": corp_meta["corp_code"]},
        )
    except Exception as exc:
        _log_request_issue("OpenDART industry code failed", ticker, exc)
        return None
    code = (payload.get("induty_code") or "").strip()
    return code or None


def get_recent_disclosures_dart(ticker: str, start_date: str, end_date: str, *, limit: int = 20) -> str:
    key = _api_key()
    if not key:
        return "<OpenDART disclosures unavailable: OPENDART_API_KEY not set>"

    stock_code = stock_code_from_ticker(ticker)
    if not stock_code:
        return f"<OpenDART disclosures unavailable: unsupported ticker format {ticker}>"
    corp_meta = _resolve_corp_meta(ticker)
    if not corp_meta:
        return f"<OpenDART disclosures unavailable: no corp code mapping found for {ticker}>"

    try:
        # 회사 지정은 명세 인자 corp_code 로 한다(stock_code 는 list.json 요청 인자가 아니다).
        # corp_code 가 있으면 명세의 '검색기간 3개월 제한'도 걸리지 않는다.
        payload = _request_json(
            "list.json",
            {
                "crtfc_key": key,
                "corp_code": corp_meta["corp_code"],
                "bgn_de": start_date.replace("-", ""),
                "end_de": end_date.replace("-", ""),
                "last_reprt_at": "Y",
                "page_count": min(limit, 100),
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
    return periodic_lookup_window(
        curr_date,
        now=None if curr_date else kst_naive_now(),
        clamp_leap_day=True,
    )


def _periodic_report_key(item: dict) -> tuple[str, str]:
    return periodic_report_key(item)


def _list_periodic_reports(corp_code: str, start: str, end: str) -> list[dict]:
    key = _api_key()
    if not key:
        raise OpenDartRequestError("OPENDART_API_KEY not set")
    params = {
        "crtfc_key": key, "corp_code": corp_code, "bgn_de": start.replace("-", ""),
        "end_de": end.replace("-", ""), "last_reprt_at": "N", "pblntf_ty": "A",
        "page_count": 100,
    }
    items = []
    total = None
    page, pages = 1, 1
    while page <= pages:
        try:
            payload = _request_json("list.json", {**params, "page_no": page}, allow_no_data=True)
        except Exception:
            if page == 1:
                raise
            raise OpenDartIncompleteReportList(f"OpenDART periodic report list failed on page {page}") from None
        if page == 1 and payload.get("status") == "013":
            return []
        try:
            rows = payload["list"]
            returned_page = int(payload["page_no"])
            count = int(payload["total_page"])
            page_total = int(payload["total_count"])
        except (KeyError, TypeError, ValueError):
            raise OpenDartIncompleteReportList("OpenDART periodic report list has invalid pagination") from None
        if page == 1:
            total = page_total
        if (
            not isinstance(rows, list) or not rows or returned_page != page
            or count < page or (page > 1 and count != pages) or total != page_total
        ):
            raise OpenDartIncompleteReportList("OpenDART periodic report list is incomplete")
        items.extend(rows)
        pages = count
        page += 1
    if (
        any(not isinstance(row, dict) or not row.get("rcept_no") for row in items)
        or len({row["rcept_no"] for row in items}) != len(items)
        or len(items) != total
    ):
        raise OpenDartIncompleteReportList("OpenDART periodic report list has missing or duplicate receipts")

    if any(not isinstance(item.get("report_nm"), str) or not item["report_nm"].strip() for item in items):
        raise OpenDartIncompleteReportList("OpenDART periodic report list has missing report names")

    periodic = [
        item for item in items
        if _base_report_name(item["report_nm"]).startswith(_PERIODIC_REPORT_NAMES)
        and "철" not in (item.get("rm") or "")
    ]
    for item in periodic:
        try:
            filed = item.get("rcept_dt") or ""
            datetime.strptime(filed, "%Y%m%d")
            datetime.strptime(_periodic_report_key(item)[1], "%Y%m")
            if len(filed) != 8 or not item.get("rcept_no"):
                raise ValueError
        except (TypeError, ValueError):
            raise OpenDartIncompleteReportList("OpenDART periodic report has invalid filing metadata") from None
    return periodic


def _latest_statement_correction(reports: list[dict]) -> str | None:
    return latest_statement_correction(reports)


def _statement_rows(payload: dict) -> list[dict]:
    return statement_rows(payload, error_cls=OpenDartRequestError)


def _statement_receipt(rows: list[dict]) -> str | None:
    return statement_receipt(rows)


@lru_cache(maxsize=256)
def _find_latest_periodic_report_cached_raw(ticker: str, curr_date: str | None = None) -> dict | None:
    """Select the report available by the analysis date and retain its revision history."""
    if not _api_key():
        raise OpenDartRequestError("OPENDART_API_KEY not set")
    corp_meta = _resolve_corp_meta_or_raise(ticker)
    if not corp_meta:
        return None

    start, cutoff = _periodic_lookup_window(curr_date)
    try:
        periodic = _list_periodic_reports(corp_meta["corp_code"], start, kst_naive_now().date().isoformat())
    except Exception as exc:
        _log_request_issue("OpenDART periodic-report lookup failed", ticker, exc)
        raise

    eligible = [item for item in periodic if item["rcept_dt"] <= cutoff.replace("-", "")]
    if not eligible:
        return None
    chosen = dict(max(eligible, key=_periodic_report_sort_key))
    key = _periodic_report_key(chosen)
    history = [item for item in periodic if _periodic_report_key(item) == key]
    chosen["period_rcept_nos"] = [item["rcept_no"] for item in history]
    chosen["latest_statement_correction"] = _latest_statement_correction(history)
    chosen["corrected_rcept_nos"] = [
        item["rcept_no"] for item in history if "정정" in item["report_nm"].split(key[0], 1)[0]
    ]
    return chosen


def _base_report_name(report_name: str) -> str:
    """'[기재정정]사업보고서 (2023.12)' → '사업보고서 (2023.12)'."""
    return base_report_name(report_name)


def _periodic_report_sort_key(item: dict) -> tuple[str, str, str]:
    return periodic_report_sort_key(item)


def _find_latest_periodic_report_cached(ticker: str, curr_date: str | None = None) -> dict | None:
    key = (ticker, curr_date)
    with _REPORT_LOOKUP_LOCK:
        waiter = _REPORT_LOOKUP_INFLIGHT.get(key)
        if waiter is None:
            waiter = Event()
            _REPORT_LOOKUP_INFLIGHT[key] = waiter
            owner = True
        else:
            owner = False
    if not owner:
        waiter.wait(timeout=20)
        return _find_latest_periodic_report_cached_raw(ticker, curr_date)
    try:
        return _find_latest_periodic_report_cached_raw(ticker, curr_date)
    finally:
        with _REPORT_LOOKUP_LOCK:
            inflight = _REPORT_LOOKUP_INFLIGHT.pop(key, None)
            if inflight is not None:
                inflight.set()


def _find_latest_periodic_report(
    ticker: str, curr_date: str | None = None, *, fresh: bool = False
) -> dict | None:
    lookup = _find_latest_periodic_report_cached_raw.__wrapped__ if fresh else _find_latest_periodic_report_cached
    report = lookup(ticker, curr_date)
    return dict(report) if report else None


def _report_code_from_name(report_name: str, fiscal_end_month: int | None = None) -> str | None:
    return report_code_from_name(report_name, fiscal_end_month)


def _report_business_year(report: dict, fiscal_end_month: int | None = None) -> str:
    """결산월이 있으면 회계연도 시작 연도. 부재/보고기간 부재는 종전 선택을 보존한다."""
    return report_business_year(report, fiscal_end_month)


def _cached_fiscal_end_month(ticker: str) -> int | None:
    """이미 받은 회사개요의 결산월만 재사용한다. company.json 요청을 추가하지 않는다."""
    stock_code = stock_code_from_ticker(ticker)
    if not stock_code:
        return None
    cached = load_latest_bundle("kr", stock_code, get_settings().bundle_ttl_seconds, scope="company_overview")
    overview = (((cached or {}).get("panels") or {}).get("company_overview") or {}).get("markdown") or ""
    return fiscal_context_from_text(str(overview))["fiscal_end_month"]


@lru_cache(maxsize=256)
def _download_document_xml_raw(rcept_no: str) -> str:
    resp = _request_response(
        "document.xml",
        {"crtfc_key": _api_key(), "rcept_no": rcept_no},
        timeout_seconds=30,
    )
    return extract_document_xml_from_zip(resp.content)


def _download_document_xml(rcept_no: str) -> str:
    with _DOCUMENT_XML_LOCK:
        waiter = _DOCUMENT_XML_INFLIGHT.get(rcept_no)
        if waiter is None:
            waiter = Event()
            _DOCUMENT_XML_INFLIGHT[rcept_no] = waiter
            owner = True
        else:
            owner = False
    if not owner:
        waiter.wait(timeout=35)
        return _download_document_xml_raw(rcept_no)
    try:
        return _download_document_xml_raw(rcept_no)
    finally:
        with _DOCUMENT_XML_LOCK:
            inflight = _DOCUMENT_XML_INFLIGHT.pop(rcept_no, None)
            if inflight is not None:
                inflight.set()


def _clean_xml_fragment(fragment: str) -> str:
    return clean_xml_fragment(fragment)


@lru_cache(maxsize=256)
def _extract_document_blocks(rcept_no: str) -> tuple[tuple[str, str], ...]:
    return extract_xml_document_blocks(_download_document_xml(rcept_no))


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

    try:
        report = _find_latest_periodic_report(ticker, curr_date, fresh=True)
    except Exception as exc:
        return f"<OpenDART financial statements unavailable: {type(exc).__name__}>"
    if not report:
        return f"<no OpenDART periodic report found for {ticker}>"

    report_name = report.get("report_nm") or "Periodic report"
    fiscal_end_month = _cached_fiscal_end_month(ticker)
    reprt_code = _report_code_from_name(report_name, fiscal_end_month)
    bsns_year = _report_business_year(report, fiscal_end_month)
    corp_meta = _resolve_corp_meta(ticker)
    if not reprt_code or not bsns_year or not corp_meta:
        return f"<OpenDART financial statements unavailable: could not resolve report metadata for {ticker}>"

    try:
        payload = _request_json(
            "fnlttSinglAcntAll.json",
            {
                "crtfc_key": key,
                "corp_code": corp_meta["corp_code"],
                "bsns_year": bsns_year,
                "reprt_code": reprt_code,
                "fs_div": fs_div,
            },
            allow_no_data=True,
        )
        rows = _statement_rows(payload)
    except Exception as exc:
        logger.warning("OpenDART financial statements failed for %s: %s", ticker, exc)
        return f"<OpenDART financial statements unavailable: {type(exc).__name__}>"

    if not rows:
        return f"<no OpenDART financial statement rows found for {ticker}>"

    selected_no = report.get("rcept_no")
    values_no = _statement_receipt(rows)
    confirmed = report.get("period_rcept_nos") or [selected_no]
    latest_correction = report.get("latest_statement_correction")
    if (
        not selected_no or not values_no or values_no not in confirmed
        or (latest_correction and values_no != latest_correction)
    ):
        return f"<OpenDART financial statements unconfirmed for {ticker}: receipt mismatch for {report_name}>"
    live = curr_date is None or curr_date == kst_naive_now().date().isoformat()
    corrected = live and values_no in report.get("corrected_rcept_nos", [])

    return format_financial_statement_details(
        ticker,
        report,
        rows,
        max_accounts=max_accounts,
        values_receipt_no=values_no,
        corrected=corrected,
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

    try:
        report = _find_latest_periodic_report(ticker, curr_date)
    except Exception as exc:
        return f"<OpenDART report body unavailable: {type(exc).__name__}>"
    if not report:
        return f"<no OpenDART periodic report found for {ticker}>"

    try:
        xml_text = _download_document_xml(report["rcept_no"])
    except Exception as exc:
        logger.warning("OpenDART report body download failed for %s: %s", ticker, exc)
        return f"<OpenDART report body unavailable: {type(exc).__name__}>"

    headings: list[str] = []
    paragraphs: list[str] = []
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
            _extract_document_blocks(report["rcept_no"])
        )
    except Exception as exc:
        logger.info("OpenDART report body parse failed for %s: %s", ticker, exc)
        fallback_headings, fallback_paragraphs = collect_report_body_blocks(
            extract_xml_regex_blocks(
                xml_text,
                max_heading_length=120,
                min_paragraph_length=30,
                max_paragraph_length=500,
            )
        )
        for heading in fallback_headings:
            if heading not in headings:
                headings.append(heading)
        for paragraph in fallback_paragraphs:
            if paragraph not in paragraphs:
                paragraphs.append(paragraph)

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
        include_link=True,
    )


def get_normalized_insider_activity_dart(
    ticker: str,
    curr_date: str | None = None,
    *,
    max_items: int = 12,
    include_major_shareholders: bool = True,
    request_timeout_seconds: float = 15,
) -> str:
    key = _api_key()
    if not key:
        return "<OpenDART insider activity unavailable: OPENDART_API_KEY not set>"

    corp_meta = _resolve_corp_meta(ticker)
    if not corp_meta:
        return f"<OpenDART insider activity unavailable: no corp code mapping found for {ticker}>"

    # elestock·majorstock 의 명세 요청 인자는 crtfc_key·corp_code 뿐이다. 서버는 기간을
    # 거르지 않고 오래된 순으로 돌려준다(005930 실측: 분석일 2024-06-15·2025-06-15·
    # 2026-10-19 모두 같은 2024-10-22~11-14 12건). 분석일까지의 건을 최신순으로 자른다.
    executive_rows: list[dict] = []
    major_rows: list[dict] = []
    failed_sections: list[str] = []
    try:
        executive_payload = _request_json(
            "elestock.json",
            {
                "crtfc_key": key,
                "corp_code": corp_meta["corp_code"],
            },
            allow_no_data=True,
            timeout_seconds=request_timeout_seconds,
        )
        executive_rows = executive_payload.get("list") or []
    except Exception as exc:
        _log_request_issue("OpenDART executive holding fetch failed", ticker, exc)
        failed_sections.append(f"executive holdings ({type(exc).__name__})")

    if include_major_shareholders:
        try:
            major_payload = _request_json(
                "majorstock.json",
                {
                    "crtfc_key": key,
                    "corp_code": corp_meta["corp_code"],
                },
                allow_no_data=True,
                timeout_seconds=request_timeout_seconds,
            )
            major_rows = major_payload.get("list") or []
        except Exception as exc:
            _log_request_issue("OpenDART major-stock holding fetch failed", ticker, exc)
            failed_sections.append(f"major-holder disclosures ({type(exc).__name__})")

    executive_rows = _latest_rows_until(executive_rows, curr_date, max_items)
    major_rows = _latest_rows_until(major_rows, curr_date, max_items)
    if not executive_rows and not major_rows:
        if failed_sections:
            # 하나라도 실패했으면 '없음'이라고 말할 수 없다.
            return f"<OpenDART insider activity unavailable: {'; '.join(failed_sections)} failed>"
        return f"<no OpenDART insider/shareholding activity found for {ticker}>"

    return format_normalized_insider_activity(
        ticker,
        executive_rows,
        major_rows,
        max_items=None,
        delta_default="0",
        failed_lines=(
            [f"- Fetch failed: {'; '.join(failed_sections)}"]
            if failed_sections
            else []
        ),
        blank_before_failed=True,
    )


def _latest_rows_until(rows: list[dict], curr_date: str | None, limit: int) -> list[dict]:
    """접수일(rcept_dt, 'YYYY-MM-DD' 또는 'YYYYMMDD')이 분석일 이하인 건을 최신순으로 limit 건."""
    return latest_rows_until(rows, curr_date, limit)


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

    try:
        report = _find_latest_periodic_report(ticker, curr_date)
    except Exception as exc:
        return f"<OpenDART note-section analysis unavailable: {type(exc).__name__}>"
    if not report:
        return f"<no OpenDART periodic report found for {ticker}>"

    try:
        xml_text = _download_document_xml(report["rcept_no"])
    except Exception as exc:
        logger.warning("OpenDART note-section download failed for %s: %s", ticker, exc)
        return f"<OpenDART note-section analysis unavailable: {type(exc).__name__}>"

    try:
        ordered_blocks = list(
            classify_opendart_note_blocks(_extract_document_blocks(report["rcept_no"]))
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
        include_link=True,
    )


__all__ = [
    "get_company_overview_dart",
    "get_financial_statement_details_dart",
    "get_normalized_insider_activity_dart",
    "get_prioritized_note_sections_dart",
    "get_recent_disclosures_dart",
    "get_recent_periodic_report_body_dart",
]
