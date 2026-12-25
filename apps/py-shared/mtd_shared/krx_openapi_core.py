"""Pure KRX OpenAPI catalog, row matching, and Markdown formatting helpers.

Shared by context-service and TradingAgents Korean market adapters. HTTP
transport, throttling, caching, API-key resolution, and credential observation
stay in the service adapters; this module only performs deterministic mapping
and rendering.
"""

from __future__ import annotations

import json
import re
from collections.abc import Callable, Iterable, Mapping, Sequence
from typing import Any
from urllib.parse import urlencode

KR_SUFFIXES = (".KS", ".KQ")
KR_NUMERIC_CODE_RE = re.compile(r"^\d{6}$")

# Per-market API groups used to resolve a bare six-digit code to a suffix.
KOREAN_MARKET_CANDIDATES = (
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


def is_korean_market_ticker(ticker: str) -> bool:
    upper = (ticker or "").strip().upper()
    return upper.endswith(KR_SUFFIXES) or bool(KR_NUMERIC_CODE_RE.fullmatch(upper))


def normalize_service_lookup_key(value: str) -> str:
    return " ".join((value or "").strip().lower().split())


def build_service_catalog(
    service_groups: Mapping[str, Mapping[str, Any]],
) -> tuple[dict[str, dict[str, str]], dict[str, str]]:
    catalog: dict[str, dict[str, str]] = {}
    name_index: dict[str, str] = {}
    for group_key, group_meta in service_groups.items():
        for service_name, api_id in group_meta["services"]:
            catalog[api_id] = {
                "api_id": api_id,
                "service_name": service_name,
                "group_key": group_key,
                "group_label": group_meta["label"],
                "path_segment": group_meta["path_segment"],
            }
            name_index[normalize_service_lookup_key(service_name)] = api_id
    return catalog, name_index


def resolve_service(
    api_id_or_name: str,
    catalog: Mapping[str, dict[str, str]],
    name_index: Mapping[str, str] | None = None,
) -> dict[str, str] | None:
    candidate = (api_id_or_name or "").strip()
    if not candidate:
        return None
    if candidate in catalog:
        return dict(catalog[candidate])
    lower_candidate = candidate.lower()
    if lower_candidate in catalog:
        return dict(catalog[lower_candidate])
    if name_index is None:
        name_index = {
            normalize_service_lookup_key(entry.get("service_name") or ""): api_id
            for api_id, entry in catalog.items()
        }
    alias = name_index.get(normalize_service_lookup_key(candidate))
    if alias and alias in catalog:
        return dict(catalog[alias])
    return None


def build_service_url(
    service: Mapping[str, str],
    params: Mapping[str, str] | None = None,
    *,
    api_root: str,
) -> str:
    query = f"?{urlencode(params)}" if params else ""
    return f"{api_root}/{service['path_segment']}/{service['api_id']}{query}"


def extract_rows(payload: Mapping[str, Any]) -> list[dict[str, Any]]:
    rows: list[dict[str, Any]] = []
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


def match_row(row: Mapping[str, Any], stock_code: str) -> bool:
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
        if normalized == stock_code or normalized.endswith(stock_code):
            return True
    return False


def resolve_ticker_from_rows(
    ticker: str,
    rows: Iterable[Mapping[str, Any]],
    *,
    suffix: str = "",
) -> str | None:
    """Return ``<UPPER_TICKER><suffix>`` when ``rows`` contain the ticker."""
    upper = (ticker or "").strip().upper()
    if not upper:
        return None
    if not any(match_row(row, upper) for row in rows):
        return None
    return f"{upper}{suffix}"


def market_api_group(ticker: str) -> dict[str, str] | None:
    upper = (ticker or "").strip().upper()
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


def format_error_block(title: str, details: str) -> str:
    return f"## {title}\nStatus: unavailable\nDetails: {details}\n"


def format_mapping_block(title: str, fields: Iterable[tuple[str, Any]]) -> str:
    lines = [f"## {title}"]
    for label, value in fields:
        if value in (None, "", [], {}):
            continue
        lines.append(f"- {label}: {value}")
    if len(lines) == 1:
        lines.append("- No official exchange fields were returned.")
    return "\n".join(lines) + "\n"


def listing_info_fields(
    resolved_ticker: str,
    market_group: Mapping[str, str],
    stock_code: str,
    matched_date: str | None,
    matched: Mapping[str, Any],
) -> list[tuple[str, Any]]:
    return [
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
    ]


def listing_info_fallback_fields(
    resolved_ticker: str,
    market_group: Mapping[str, str],
    stock_code: str,
    snapshot_row: Mapping[str, Any],
    snapshot_date: str | None,
) -> list[tuple[str, Any]]:
    return [
        ("Ticker", resolved_ticker),
        ("Stock code", stock_code),
        ("Issue code", snapshot_row.get("ISU_CD")),
        ("Korean name", snapshot_row.get("ISU_NM") or snapshot_row.get("ISU_ABBRV")),
        ("Market", snapshot_row.get("MKT_NM") or market_group["market_name"]),
        ("Snapshot trade date", snapshot_row.get("BAS_DD") or snapshot_date),
        ("Market cap", snapshot_row.get("MKTCAP")),
        ("Listed shares", snapshot_row.get("LIST_SHRS")),
        ("Source note", "Base listing API returned no rows; using official daily trading snapshot fields."),
    ]


def format_listing_info_block(
    resolved_ticker: str,
    market_group: Mapping[str, str],
    stock_code: str,
    matched_date: str | None,
    matched: Mapping[str, Any],
    *,
    format_block: Callable[[str, Iterable[tuple[str, Any]]], str] = format_mapping_block,
) -> str:
    return format_block(
        f"KRX Listing Info ({market_group['market_name']})",
        listing_info_fields(resolved_ticker, market_group, stock_code, matched_date, matched),
    )


def format_listing_info_fallback_block(
    resolved_ticker: str,
    market_group: Mapping[str, str],
    stock_code: str,
    snapshot_row: Mapping[str, Any],
    snapshot_date: str | None,
    *,
    format_block: Callable[[str, Iterable[tuple[str, Any]]], str] = format_mapping_block,
) -> str:
    return format_block(
        f"KRX Listing Info ({market_group['market_name']}, fallback via daily trading snapshot)",
        listing_info_fallback_fields(
            resolved_ticker,
            market_group,
            stock_code,
            snapshot_row,
            snapshot_date,
        ),
    )


def market_snapshot_fields(
    resolved_ticker: str,
    stock_code: str,
    matched: Mapping[str, Any],
    date_yyyymmdd: str | None,
) -> list[tuple[str, Any]]:
    return [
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
    ]


def format_market_snapshot_block(
    resolved_ticker: str,
    market_group: Mapping[str, str],
    stock_code: str,
    matched: Mapping[str, Any],
    date_yyyymmdd: str | None,
    *,
    format_block: Callable[[str, Iterable[tuple[str, Any]]], str] = format_mapping_block,
) -> str:
    return format_block(
        f"KRX Daily Trading Snapshot ({market_group['market_name']})",
        market_snapshot_fields(resolved_ticker, stock_code, matched, date_yyyymmdd),
    )


def format_service_result_block(
    service: Mapping[str, str],
    params: Mapping[str, str],
    rows: Sequence[Mapping[str, Any]],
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


def format_service_catalog(
    service_groups: Mapping[str, Mapping[str, Any]],
    group: str | None = None,
    *,
    min_interval_seconds: float,
    cache_ttl_seconds: int,
    format_error: Callable[[str, str], str] = format_error_block,
) -> str:
    normalized_group = normalize_service_lookup_key(group or "")
    if normalized_group:
        group_meta = service_groups.get(normalized_group)
        if not group_meta:
            return format_error(
                "KRX Service Catalog",
                f"Unknown KRX service group: {group}",
            )
        groups = [(normalized_group, group_meta)]
    else:
        groups = list(service_groups.items())

    lines = ["## KRX Service Catalog"]
    lines.append(
        f"- Safety: calls are throttled to >= {min_interval_seconds:.2f}s apart "
        f"and cached for {cache_ttl_seconds}s to reduce the chance of KRX blocking."
    )
    for group_key, group_meta in groups:
        lines.append(f"### {group_meta['label']} ({group_key})")
        for service_name, api_id in group_meta["services"]:
            lines.append(f"- {service_name}: {api_id}")
    return "\n".join(lines) + "\n"


__all__ = [
    "KOREAN_MARKET_CANDIDATES",
    "KR_NUMERIC_CODE_RE",
    "KR_SUFFIXES",
    "build_service_catalog",
    "build_service_url",
    "extract_rows",
    "format_error_block",
    "format_listing_info_block",
    "format_listing_info_fallback_block",
    "format_mapping_block",
    "format_market_snapshot_block",
    "format_service_catalog",
    "format_service_result_block",
    "is_korean_market_ticker",
    "listing_info_fallback_fields",
    "listing_info_fields",
    "market_api_group",
    "market_snapshot_fields",
    "match_row",
    "normalize_service_lookup_key",
    "resolve_service",
    "resolve_ticker_from_rows",
]
