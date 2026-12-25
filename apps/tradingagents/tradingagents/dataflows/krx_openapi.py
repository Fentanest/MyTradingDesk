import json
import os
import time
from collections.abc import Iterable
from datetime import datetime, timedelta
from threading import Lock
from typing import Any
from urllib.request import Request, urlopen

from mtd_shared import krx_openapi_core
from mtd_shared.symbols import stock_code_from_ticker

from tradingagents.dataflows.market_profile import is_korean_market_ticker

KRX_API_ROOT = "https://data-dbg.krx.co.kr/svc/apis"
KRX_OPENAPI_KEY_ENV = "KRX_OPENAPI_KEY"
KRX_MIN_INTERVAL_SECONDS = 0.75
KRX_CACHE_TTL_SECONDS = 900

KRX_SERVICE_GROUPS: dict[str, dict[str, Any]] = {
    "indices": {
        "path_segment": "idx",
        "label": "Indices",
        "services": [
            ("KRX 시리즈 일별시세정보", "krx_dd_trd"),
            ("KOSPI 시리즈 일별시세정보", "kospi_dd_trd"),
            ("KOSDAQ 시리즈 일별시세정보", "kosdaq_dd_trd"),
            ("채권지수 시세정보", "bon_dd_trd"),
            ("파생상품지수 시세정보", "drvprod_dd_trd"),
        ],
    },
    "stocks": {
        "path_segment": "sto",
        "label": "Stocks",
        "services": [
            ("유가증권 일별매매정보", "stk_bydd_trd"),
            ("코스닥 일별매매정보", "ksq_bydd_trd"),
            ("코넥스 일별매매정보", "knx_bydd_trd"),
            ("신주인수권증권 일별매매정보", "sw_bydd_trd"),
            ("신주인수권증서 일별매매정보", "sr_bydd_trd"),
            ("유가증권 종목기본정보", "stk_isu_base_info"),
            ("코스닥 종목기본정보", "ksq_isu_base_info"),
            ("코넥스 종목기본정보", "knx_isu_base_info"),
        ],
    },
    "etp": {
        "path_segment": "etp",
        "label": "Exchange Traded Products",
        "services": [
            ("ETF 일별매매정보", "etf_bydd_trd"),
            ("ETN 일별매매정보", "etn_bydd_trd"),
            ("ELW 일별매매정보", "elw_bydd_trd"),
        ],
    },
    "bonds": {
        "path_segment": "bon",
        "label": "Bonds",
        "services": [
            ("국채전문유통시장 일별매매정보", "kts_bydd_trd"),
            ("일반채권시장 일별매매정보", "bnd_bydd_trd"),
            ("소액채권시장 일별매매정보", "smb_bydd_trd"),
        ],
    },
    "derivatives": {
        "path_segment": "drv",
        "label": "Derivatives",
        "services": [
            ("선물 일별매매정보 (주식선물外)", "fut_bydd_trd"),
            ("주식선물(유가) 일별매매정보", "eqsfu_stk_bydd_trd"),
            ("주식선물(코스닥) 일별매매정보", "eqkfu_ksq_bydd_trd"),
            ("옵션 일별매매정보 (주식옵션外)", "opt_bydd_trd"),
            ("주식옵션(유가) 일별매매정보", "eqsop_bydd_trd"),
            ("주식옵션(코스닥) 일별매매정보", "eqkop_bydd_trd"),
        ],
    },
    "general": {
        "path_segment": "gen",
        "label": "General Commodities",
        "services": [
            ("석유시장 일별매매정보", "oil_bydd_trd"),
            ("금시장 일별매매정보", "gold_bydd_trd"),
            ("배출권 시장 일별매매정보", "ets_bydd_trd"),
        ],
    },
    "esg": {
        "path_segment": "esg",
        "label": "ESG",
        "services": [
            ("사회책임투자채권 정보", "sri_bond_info"),
            ("ESG 지수", "esg_index_info"),
            ("ESG 증권상품", "esg_etp_info"),
        ],
    },
}

KRX_SERVICE_CATALOG, KRX_SERVICE_NAME_INDEX = krx_openapi_core.build_service_catalog(
    KRX_SERVICE_GROUPS
)

_REQUEST_CACHE: dict[str, dict[str, Any]] = {}
_REQUEST_LOCK = Lock()
_LAST_REQUEST_TS = 0.0
_RESOLVED_TICKER_CACHE: dict[str, str] = {}


def _get_api_key() -> str | None:
    return os.getenv(KRX_OPENAPI_KEY_ENV)


def _stock_code_from_ticker(ticker: str) -> str:
    return stock_code_from_ticker(ticker) or (ticker or "").strip().upper()


def resolve_korean_ticker_symbol(ticker: str, curr_date: str | None = None) -> str:
    upper = (ticker or "").strip().upper()
    if upper.endswith(krx_openapi_core.KR_SUFFIXES):
        return upper
    if not krx_openapi_core.KR_NUMERIC_CODE_RE.fullmatch(upper):
        return upper

    cached = _RESOLVED_TICKER_CACHE.get(upper)
    if cached:
        return cached

    for suffix, group in krx_openapi_core.KOREAN_MARKET_CANDIDATES:
        for date_yyyymmdd in _candidate_dates(curr_date):
            response = _request_krx(group["listing_api"], {"basDd": date_yyyymmdd})
            if not response["ok"]:
                continue
            payload = response["payload"] or {}
            if payload.get("respCode") == "401":
                continue
            rows = _extract_rows(payload)
            resolved = krx_openapi_core.resolve_ticker_from_rows(upper, rows, suffix=suffix)
            if resolved:
                _RESOLVED_TICKER_CACHE[upper] = resolved
                return resolved

    for suffix, group in krx_openapi_core.KOREAN_MARKET_CANDIDATES:
        for date_yyyymmdd in _candidate_dates(curr_date):
            response = _request_krx(group["snapshot_api"], {"basDd": date_yyyymmdd})
            if not response["ok"]:
                continue
            payload = response["payload"] or {}
            if payload.get("respCode") == "401":
                continue
            rows = _extract_rows(payload)
            resolved = krx_openapi_core.resolve_ticker_from_rows(upper, rows, suffix=suffix)
            if resolved:
                _RESOLVED_TICKER_CACHE[upper] = resolved
                return resolved

    return upper


def _resolve_market_api_group(ticker: str, curr_date: str | None = None) -> dict[str, str] | None:
    upper = resolve_korean_ticker_symbol(ticker, curr_date)
    return krx_openapi_core.market_api_group(upper)


def _format_date_for_krx(curr_date: str | None) -> str:
    if curr_date:
        return curr_date.replace("-", "")
    return datetime.now().strftime("%Y%m%d")


def _normalize_service_lookup_key(value: str) -> str:
    return krx_openapi_core.normalize_service_lookup_key(value)


def _resolve_service(api_id_or_name: str) -> dict[str, str] | None:
    return krx_openapi_core.resolve_service(
        api_id_or_name,
        KRX_SERVICE_CATALOG,
        KRX_SERVICE_NAME_INDEX,
    )


def _build_service_url(service: dict[str, str], params: dict[str, str] | None = None) -> str:
    return krx_openapi_core.build_service_url(service, params, api_root=KRX_API_ROOT)


def _throttle_krx_requests() -> None:
    global _LAST_REQUEST_TS
    with _REQUEST_LOCK:
        now = time.monotonic()
        wait_seconds = KRX_MIN_INTERVAL_SECONDS - (now - _LAST_REQUEST_TS)
        if wait_seconds > 0:
            time.sleep(wait_seconds)
        _LAST_REQUEST_TS = time.monotonic()


def _request_krx(
    api_id_or_name: str,
    params: dict[str, str] | None = None,
) -> dict[str, Any]:
    api_key = _get_api_key()
    if not api_key:
        return {
            "ok": False,
            "error": f"{KRX_OPENAPI_KEY_ENV} is not configured.",
            "status": None,
            "payload": None,
            "service": None,
            "url": None,
        }

    service = _resolve_service(api_id_or_name)
    if not service:
        return {
            "ok": False,
            "error": f"Unknown KRX service: {api_id_or_name}",
            "status": None,
            "payload": None,
            "service": None,
            "url": None,
        }

    normalized_params = {
        str(key): str(value)
        for key, value in (params or {}).items()
        if value not in (None, "")
    }
    url = _build_service_url(service, normalized_params or None)
    cache_key = f"{service['api_id']}::{json.dumps(normalized_params, ensure_ascii=False, sort_keys=True)}"
    cached = _REQUEST_CACHE.get(cache_key)
    now = time.time()
    if cached and cached["expires_at"] > now:
        return cached["response"]

    _throttle_krx_requests()
    request = Request(
        url,
        headers={
            "AUTH_KEY": api_key,
            "User-Agent": "TradingAgents/1.0",
            "Accept": "application/json",
        },
    )
    try:
        with urlopen(request, timeout=20) as response:
            payload = json.loads(response.read().decode("utf-8"))
            result = {
                "ok": True,
                "error": None,
                "status": getattr(response, "status", None),
                "payload": payload,
                "service": service,
                "url": url,
            }
    except Exception as exc:
        result = {
            "ok": False,
            "error": str(exc),
            "status": None,
            "payload": None,
            "service": service,
            "url": url,
        }

    _REQUEST_CACHE[cache_key] = {
        "expires_at": now + KRX_CACHE_TTL_SECONDS,
        "response": result,
    }
    return result


def _extract_rows(payload: dict[str, Any]) -> list[dict[str, Any]]:
    return krx_openapi_core.extract_rows(payload)


def _match_row(row: dict[str, Any], stock_code: str) -> bool:
    return krx_openapi_core.match_row(row, stock_code)


def _format_error_block(title: str, details: str) -> str:
    return krx_openapi_core.format_error_block(title, details)


def _format_mapping_block(title: str, fields: Iterable[tuple[str, Any]]) -> str:
    return krx_openapi_core.format_mapping_block(title, fields)


def _format_service_result_block(
    service: dict[str, str],
    params: dict[str, str],
    rows: list[dict[str, Any]],
    *,
    max_rows: int = 5,
) -> str:
    return krx_openapi_core.format_service_result_block(
        service,
        params,
        rows,
        max_rows=max_rows,
    )


def list_supported_krx_services(group: str | None = None) -> str:
    return krx_openapi_core.format_service_catalog(
        KRX_SERVICE_GROUPS,
        group,
        min_interval_seconds=KRX_MIN_INTERVAL_SECONDS,
        cache_ttl_seconds=KRX_CACHE_TTL_SECONDS,
        format_error=_format_error_block,
    )


def get_krx_service_data(
    api_id_or_name: str,
    params: dict[str, str] | None = None,
    *,
    max_rows: int = 5,
) -> str:
    response = _request_krx(api_id_or_name, params)
    service = response.get("service")
    title = (
        f"KRX Service Result - {service['service_name']}"
        if service
        else "KRX Service Result"
    )
    if not response["ok"]:
        return _format_error_block(
            title,
            f"Request failed for {api_id_or_name}: {response['error']}",
        )

    payload = response["payload"] or {}
    if payload.get("respCode") == "401":
        return _format_error_block(
            title,
            "The configured KRX OpenAPI key is not authorized for this service.",
        )

    rows = _extract_rows(payload)
    return _format_service_result_block(service, params or {}, rows, max_rows=max_rows)


def get_listing_info_krx(ticker: str, curr_date: str | None = None) -> str:
    resolved_ticker = resolve_korean_ticker_symbol(ticker, curr_date)
    if not is_korean_market_ticker(resolved_ticker):
        return _format_error_block(
            "KRX Listing Info",
            f"{ticker} is not a Korea-listed ticker with `.KS` or `.KQ` suffix.",
        )

    market_group = _resolve_market_api_group(resolved_ticker, curr_date)
    if not market_group:
        return _format_error_block("KRX Listing Info", f"Unsupported market for {ticker}.")

    stock_code = _stock_code_from_ticker(resolved_ticker)
    matched = None
    last_error = None
    matched_date = None
    for date_yyyymmdd in _candidate_dates(curr_date):
        response = _request_krx(
            market_group["listing_api"],
            {"basDd": date_yyyymmdd},
        )
        if not response["ok"]:
            last_error = response["error"]
            continue

        payload = response["payload"] or {}
        if payload.get("respCode") == "401":
            return _format_error_block(
                "KRX Listing Info",
                "The configured KRX OpenAPI key is not authorized for this service.",
            )

        rows = _extract_rows(payload)
        matched = next((row for row in rows if _match_row(row, stock_code)), None)
        if matched:
            matched_date = date_yyyymmdd
            break

    if not matched:
        snapshot_row, snapshot_date, _, snapshot_error = _find_snapshot_row_for_ticker(
            resolved_ticker,
            curr_date,
        )
        if snapshot_row:
            return krx_openapi_core.format_listing_info_fallback_block(
                resolved_ticker,
                market_group,
                stock_code,
                snapshot_row,
                snapshot_date,
                format_block=_format_mapping_block,
            )
        return _format_error_block(
            "KRX Listing Info",
            f"No exchange listing row was found for {ticker}. Last listing error: {last_error or 'none'}. Snapshot fallback error: {snapshot_error or 'none'}",
        )

    return krx_openapi_core.format_listing_info_block(
        resolved_ticker,
        market_group,
        stock_code,
        matched_date,
        matched,
        format_block=_format_mapping_block,
    )


def _candidate_dates(curr_date: str | None) -> list[str]:
    base = datetime.strptime(_format_date_for_krx(curr_date), "%Y%m%d")
    return [
        (base - timedelta(days=offset)).strftime("%Y%m%d")
        for offset in range(0, 7)
    ]


def _find_snapshot_row_for_ticker(
    ticker: str,
    curr_date: str | None,
) -> tuple[dict[str, Any] | None, str | None, dict[str, str] | None, str | None]:
    resolved_ticker = resolve_korean_ticker_symbol(ticker, curr_date)
    market_group = _resolve_market_api_group(resolved_ticker, curr_date)
    if not market_group:
        return None, None, None, "Unsupported market."

    stock_code = _stock_code_from_ticker(resolved_ticker)
    last_error = None
    for date_yyyymmdd in _candidate_dates(curr_date):
        response = _request_krx(
            market_group["snapshot_api"],
            {"basDd": date_yyyymmdd},
        )
        if not response["ok"]:
            last_error = response["error"]
            continue

        payload = response["payload"] or {}
        if payload.get("respCode") == "401":
            return None, None, market_group, "The configured KRX OpenAPI key is not authorized for this service."

        rows = _extract_rows(payload)
        matched = next((row for row in rows if _match_row(row, stock_code)), None)
        if matched:
            return matched, date_yyyymmdd, market_group, None

    return None, None, market_group, last_error


def get_market_snapshot_krx(ticker: str, curr_date: str | None) -> str:
    resolved_ticker = resolve_korean_ticker_symbol(ticker, curr_date)
    if not is_korean_market_ticker(resolved_ticker):
        return _format_error_block(
            "KRX Daily Trading Snapshot",
            f"{ticker} is not a Korea-listed ticker with `.KS` or `.KQ` suffix.",
        )

    market_group = _resolve_market_api_group(resolved_ticker, curr_date)
    if not market_group:
        return _format_error_block(
            "KRX Daily Trading Snapshot",
            f"Unsupported market for {ticker}.",
        )

    stock_code = _stock_code_from_ticker(resolved_ticker)
    matched, date_yyyymmdd, _, last_error = _find_snapshot_row_for_ticker(
        resolved_ticker,
        curr_date,
    )
    if matched:
        return krx_openapi_core.format_market_snapshot_block(
            resolved_ticker,
            market_group,
            stock_code,
            matched,
            date_yyyymmdd,
            format_block=_format_mapping_block,
        )

    return _format_error_block(
        "KRX Daily Trading Snapshot",
        f"No exchange snapshot row was found for {ticker}. Last error: {last_error or 'none'}",
    )
