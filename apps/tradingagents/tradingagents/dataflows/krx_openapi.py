import json
import os
import re
import time
from datetime import datetime, timedelta
from threading import Lock
from typing import Any, Dict, Iterable, List, Optional
from urllib.parse import urlencode
from urllib.request import Request, urlopen

from tradingagents.dataflows.market_profile import is_korean_market_ticker


KRX_API_ROOT = "https://data-dbg.krx.co.kr/svc/apis"
KRX_OPENAPI_KEY_ENV = "KRX_OPENAPI_KEY"
KRX_MIN_INTERVAL_SECONDS = 0.75
KRX_CACHE_TTL_SECONDS = 900

KRX_SERVICE_GROUPS: Dict[str, Dict[str, Any]] = {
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

KRX_SERVICE_CATALOG: Dict[str, Dict[str, str]] = {}
KRX_SERVICE_NAME_INDEX: Dict[str, str] = {}
for group_key, group_meta in KRX_SERVICE_GROUPS.items():
    for service_name, api_id in group_meta["services"]:
        KRX_SERVICE_CATALOG[api_id] = {
            "api_id": api_id,
            "service_name": service_name,
            "group_key": group_key,
            "group_label": group_meta["label"],
            "path_segment": group_meta["path_segment"],
        }
        KRX_SERVICE_NAME_INDEX[service_name.strip().lower()] = api_id

_REQUEST_CACHE: Dict[str, Dict[str, Any]] = {}
_REQUEST_LOCK = Lock()
_LAST_REQUEST_TS = 0.0
_RESOLVED_TICKER_CACHE: Dict[str, str] = {}
_KR_NUMERIC_CODE_RE = re.compile(r"^\d{6}$")


def _get_api_key() -> Optional[str]:
    return os.getenv(KRX_OPENAPI_KEY_ENV)


def _stock_code_from_ticker(ticker: str) -> str:
    upper = ticker.upper()
    for suffix in (".KS", ".KQ"):
        if upper.endswith(suffix):
            return upper[:-len(suffix)]
    return upper


def resolve_korean_ticker_symbol(ticker: str, curr_date: Optional[str] = None) -> str:
    upper = (ticker or "").strip().upper()
    if upper.endswith((".KS", ".KQ")):
        return upper
    if not _KR_NUMERIC_CODE_RE.fullmatch(upper):
        return upper

    cached = _RESOLVED_TICKER_CACHE.get(upper)
    if cached:
        return cached

    market_candidates = (
        (
            ".KS",
            {
                "listing_api": "stk_isu_base_info",
                "snapshot_api": "stk_bydd_trd",
                "market_name": "KOSPI",
            },
        ),
        (
            ".KQ",
            {
                "listing_api": "ksq_isu_base_info",
                "snapshot_api": "ksq_bydd_trd",
                "market_name": "KOSDAQ",
            },
        ),
    )

    for suffix, group in market_candidates:
        for date_yyyymmdd in _candidate_dates(curr_date):
            response = _request_krx(group["listing_api"], {"basDd": date_yyyymmdd})
            if not response["ok"]:
                continue
            payload = response["payload"] or {}
            if payload.get("respCode") == "401":
                continue
            rows = _extract_rows(payload)
            matched = next((row for row in rows if _match_row(row, upper)), None)
            if matched:
                resolved = f"{upper}{suffix}"
                _RESOLVED_TICKER_CACHE[upper] = resolved
                return resolved

    for suffix, group in market_candidates:
        for date_yyyymmdd in _candidate_dates(curr_date):
            response = _request_krx(group["snapshot_api"], {"basDd": date_yyyymmdd})
            if not response["ok"]:
                continue
            payload = response["payload"] or {}
            if payload.get("respCode") == "401":
                continue
            rows = _extract_rows(payload)
            matched = next((row for row in rows if _match_row(row, upper)), None)
            if matched:
                resolved = f"{upper}{suffix}"
                _RESOLVED_TICKER_CACHE[upper] = resolved
                return resolved

    return upper


def _resolve_market_api_group(ticker: str, curr_date: Optional[str] = None) -> Optional[Dict[str, str]]:
    upper = resolve_korean_ticker_symbol(ticker, curr_date)
    if upper.endswith(".KS"):
        return {
            "listing_api": "stk_isu_base_info",
            "snapshot_api": "stk_bydd_trd",
            "market_name": "KOSPI",
        }
    if upper.endswith(".KQ"):
        return {
            "listing_api": "ksq_isu_base_info",
            "snapshot_api": "ksq_bydd_trd",
            "market_name": "KOSDAQ",
        }
    return None


def _format_date_for_krx(curr_date: Optional[str]) -> str:
    if curr_date:
        return curr_date.replace("-", "")
    return datetime.now().strftime("%Y%m%d")


def _normalize_service_lookup_key(value: str) -> str:
    return " ".join((value or "").strip().lower().split())


def _resolve_service(api_id_or_name: str) -> Optional[Dict[str, str]]:
    candidate = (api_id_or_name or "").strip()
    if not candidate:
        return None
    if candidate in KRX_SERVICE_CATALOG:
        return KRX_SERVICE_CATALOG[candidate]
    lower_candidate = candidate.lower()
    if lower_candidate in KRX_SERVICE_CATALOG:
        return KRX_SERVICE_CATALOG[lower_candidate]
    alias = KRX_SERVICE_NAME_INDEX.get(_normalize_service_lookup_key(candidate))
    if alias:
        return KRX_SERVICE_CATALOG.get(alias)
    return None


def _build_service_url(service: Dict[str, str], params: Optional[Dict[str, str]] = None) -> str:
    query = f"?{urlencode(params)}" if params else ""
    return f"{KRX_API_ROOT}/{service['path_segment']}/{service['api_id']}{query}"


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
    params: Optional[Dict[str, str]] = None,
) -> Dict[str, Any]:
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


def _extract_rows(payload: Dict[str, Any]) -> List[Dict[str, Any]]:
    rows: List[Dict[str, Any]] = []
    if not isinstance(payload, dict):
        return rows
    for key, value in payload.items():
        if not key.startswith("OutBlock"):
            continue
        if isinstance(value, list):
            rows.extend(item for item in value if isinstance(item, dict))
        elif isinstance(value, dict):
            rows.append(value)
    return rows


def _match_row(row: Dict[str, Any], stock_code: str) -> bool:
    candidate_fields = (
        "ISU_CD",
        "ISU_SRT_CD",
        "STD_ISU_SRT_CD",
        "STK_CD",
        "ISU_NM",
        "ISU_ABBRV",
    )
    for field in candidate_fields:
        value = row.get(field)
        if not value:
            continue
        normalized = str(value).upper()
        if normalized == stock_code:
            return True
        if normalized.endswith(stock_code):
            return True
    return False


def _format_error_block(title: str, details: str) -> str:
    return f"## {title}\nStatus: unavailable\nDetails: {details}\n"


def _format_mapping_block(title: str, fields: Iterable[tuple[str, Any]]) -> str:
    lines = [f"## {title}"]
    for label, value in fields:
        if value in (None, "", [], {}):
            continue
        lines.append(f"- {label}: {value}")
    if len(lines) == 1:
        lines.append("- No official exchange fields were returned.")
    return "\n".join(lines) + "\n"


def _format_service_result_block(
    service: Dict[str, str],
    params: Dict[str, str],
    rows: List[Dict[str, Any]],
    *,
    max_rows: int = 5,
) -> str:
    title = f"KRX Service Result - {service['service_name']}"
    lines = [f"## {title}"]
    lines.append(f"- API ID: {service['api_id']}")
    lines.append(f"- Group: {service['group_label']}")
    if params:
        lines.append(
            "- Request params: "
            + json.dumps(params, ensure_ascii=False, sort_keys=True)
        )
    else:
        lines.append("- Request params: {}")
    if not rows:
        lines.append("- No rows were returned.")
        return "\n".join(lines) + "\n"

    lines.append(f"- Returned rows: {len(rows)}")
    for index, row in enumerate(rows[:max_rows], start=1):
        lines.append(f"### Row {index}")
        lines.append(f"- Data: {json.dumps(row, ensure_ascii=False, sort_keys=True)}")
    remaining = len(rows) - min(len(rows), max_rows)
    if remaining > 0:
        lines.append(f"- Additional rows omitted: {remaining}")
    return "\n".join(lines) + "\n"


def list_supported_krx_services(group: Optional[str] = None) -> str:
    normalized_group = _normalize_service_lookup_key(group or "")
    if normalized_group:
        group_meta = KRX_SERVICE_GROUPS.get(normalized_group)
        if not group_meta:
            return _format_error_block(
                "KRX Service Catalog",
                f"Unknown KRX service group: {group}",
            )
        groups = [(normalized_group, group_meta)]
    else:
        groups = list(KRX_SERVICE_GROUPS.items())

    lines = ["## KRX Service Catalog"]
    lines.append(
        f"- Safety: calls are throttled to >= {KRX_MIN_INTERVAL_SECONDS:.2f}s apart "
        f"and cached for {KRX_CACHE_TTL_SECONDS}s to reduce the chance of KRX blocking."
    )
    for group_key, group_meta in groups:
        lines.append(f"### {group_meta['label']} ({group_key})")
        for service_name, api_id in group_meta["services"]:
            lines.append(f"- {service_name}: {api_id}")
    return "\n".join(lines) + "\n"


def get_krx_service_data(
    api_id_or_name: str,
    params: Optional[Dict[str, str]] = None,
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


def get_listing_info_krx(ticker: str, curr_date: Optional[str] = None) -> str:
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
            return _format_mapping_block(
                f"KRX Listing Info ({market_group['market_name']}, fallback via daily trading snapshot)",
                [
                    ("Ticker", resolved_ticker),
                    ("Stock code", stock_code),
                    ("Issue code", snapshot_row.get("ISU_CD")),
                    ("Korean name", snapshot_row.get("ISU_NM") or snapshot_row.get("ISU_ABBRV")),
                    ("Market", snapshot_row.get("MKT_NM") or market_group["market_name"]),
                    ("Snapshot trade date", snapshot_row.get("BAS_DD") or snapshot_date),
                    ("Market cap", snapshot_row.get("MKTCAP")),
                    ("Listed shares", snapshot_row.get("LIST_SHRS")),
                    ("Source note", "Base listing API returned no rows; using official daily trading snapshot fields."),
                ],
            )
        return _format_error_block(
            "KRX Listing Info",
            f"No exchange listing row was found for {ticker}. Last listing error: {last_error or 'none'}. Snapshot fallback error: {snapshot_error or 'none'}",
        )

    return _format_mapping_block(
        f"KRX Listing Info ({market_group['market_name']})",
        [
            ("Ticker", resolved_ticker),
            ("Stock code", stock_code),
            ("Listing snapshot date", matched_date),
            ("Issue code", matched.get("ISU_CD")),
            ("Short code", matched.get("ISU_SRT_CD") or matched.get("STD_ISU_SRT_CD")),
            ("Korean name", matched.get("ISU_ABBRV")),
            ("English name", matched.get("ISU_ENG_NM")),
            ("Market", matched.get("MKT_NM") or matched.get("MKT_TP_NM") or market_group["market_name"]),
            ("Listing date", matched.get("LIST_DD")),
            ("Par value", matched.get("PARVAL")),
            ("Listed shares", matched.get("LIST_SHRS")),
            ("Product type", matched.get("PROD_TP_NM") or matched.get("SECUGRP_NM")),
            ("Security type", matched.get("KIND_STKCERT_TP_NM")),
            ("Section", matched.get("SECT_TP_NM")),
            ("Industry", matched.get("INDTP_NM")),
        ],
    )


def _candidate_dates(curr_date: Optional[str]) -> List[str]:
    base = datetime.strptime(_format_date_for_krx(curr_date), "%Y%m%d")
    return [
        (base - timedelta(days=offset)).strftime("%Y%m%d")
        for offset in range(0, 7)
    ]


def _find_snapshot_row_for_ticker(
    ticker: str,
    curr_date: Optional[str],
) -> tuple[Optional[Dict[str, Any]], Optional[str], Optional[Dict[str, str]], Optional[str]]:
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


def get_market_snapshot_krx(ticker: str, curr_date: Optional[str]) -> str:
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
        return _format_mapping_block(
            f"KRX Daily Trading Snapshot ({market_group['market_name']})",
            [
                ("Ticker", resolved_ticker),
                ("Trade date", matched.get("BAS_DD") or matched.get("TRD_DD") or date_yyyymmdd),
                ("Stock code", stock_code),
                ("Issue code", matched.get("ISU_CD")),
                ("Name", matched.get("ISU_NM") or matched.get("ISU_ABBRV")),
                ("Close", matched.get("TDD_CLSPRC")),
                ("Change", matched.get("CMPPREVDD_PRC")),
                ("Rate", matched.get("FLUC_RT")),
                ("Open", matched.get("TDD_OPNPRC")),
                ("High", matched.get("TDD_HGPRC")),
                ("Low", matched.get("TDD_LWPRC")),
                ("Volume", matched.get("ACC_TRDVOL")),
                ("Value", matched.get("ACC_TRDVAL")),
                ("Market cap", matched.get("MKTCAP")),
                ("Listed shares", matched.get("LIST_SHRS")),
            ],
        )

    return _format_error_block(
        "KRX Daily Trading Snapshot",
        f"No exchange snapshot row was found for {ticker}. Last error: {last_error or 'none'}",
    )
