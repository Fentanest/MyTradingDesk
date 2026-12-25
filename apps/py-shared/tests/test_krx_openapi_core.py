from __future__ import annotations

import json

from mtd_shared.krx_openapi_core import (
    KOREAN_MARKET_CANDIDATES,
    KR_NUMERIC_CODE_RE,
    KR_SUFFIXES,
    build_service_catalog,
    build_service_url,
    extract_rows,
    format_error_block,
    format_listing_info_block,
    format_listing_info_fallback_block,
    format_mapping_block,
    format_market_snapshot_block,
    format_service_catalog,
    format_service_result_block,
    is_korean_market_ticker,
    listing_info_fallback_fields,
    listing_info_fields,
    market_api_group,
    market_snapshot_fields,
    match_row,
    normalize_service_lookup_key,
    resolve_service,
    resolve_ticker_from_rows,
)

SERVICE_GROUPS = {
    "stocks": {
        "path_segment": "sto",
        "label": "Stocks",
        "services": [
            ("유가증권 일별매매정보", "stk_bydd_trd"),
            ("코스닥 종목기본정보", "ksq_isu_base_info"),
        ],
    },
    "derivatives": {
        "path_segment": "drv",
        "label": "Derivatives",
        "services": [
            ("주식선물(유가) 일별매매정보", "eqsfu_stk_bydd_trd"),
        ],
    },
}


def test_service_lookup_key_and_catalog() -> None:
    assert normalize_service_lookup_key("  코스닥   종목기본정보 ") == "코스닥 종목기본정보"
    assert normalize_service_lookup_key(None) == ""
    catalog, name_index = build_service_catalog(SERVICE_GROUPS)
    assert catalog["stk_bydd_trd"] == {
        "api_id": "stk_bydd_trd",
        "service_name": "유가증권 일별매매정보",
        "group_key": "stocks",
        "group_label": "Stocks",
        "path_segment": "sto",
    }
    assert name_index["유가증권 일별매매정보"] == "stk_bydd_trd"
    assert name_index["주식선물(유가) 일별매매정보"] == "eqsfu_stk_bydd_trd"


def test_resolve_service_by_id_case_and_name() -> None:
    catalog, name_index = build_service_catalog(SERVICE_GROUPS)
    assert resolve_service("stk_bydd_trd", catalog, name_index)["api_id"] == "stk_bydd_trd"
    assert resolve_service(" STK_BYDD_TRD ", catalog, name_index)["api_id"] == "stk_bydd_trd"
    assert (
        resolve_service("  코스닥   종목기본정보 ", catalog, name_index)["api_id"]
        == "ksq_isu_base_info"
    )
    assert resolve_service("  코스닥   종목기본정보 ", catalog)["api_id"] == "ksq_isu_base_info"
    assert resolve_service("", catalog, name_index) is None
    assert resolve_service("missing", catalog, name_index) is None


def test_build_service_url_is_pure_and_encodes_query() -> None:
    service = {"path_segment": "sto", "api_id": "stk_bydd_trd"}
    assert build_service_url(service, api_root="https://example.test/apis") == (
        "https://example.test/apis/sto/stk_bydd_trd"
    )
    assert build_service_url(
        service,
        {"basDd": "20260523", "name": "삼성 전자"},
        api_root="https://example.test/apis",
    ) == (
        "https://example.test/apis/sto/stk_bydd_trd"
        "?basDd=20260523&name=%EC%82%BC%EC%84%B1+%EC%A0%84%EC%9E%90"
    )


def test_extract_rows_collects_outblock_lists_and_dicts() -> None:
    payload = {
        "respCode": "000",
        "OutBlock_1": [
            {"ISU_SRT_CD": "005930"},
            "ignored",
            {"ISU_SRT_CD": "000660"},
        ],
        "OutBlock_2": {"ISU_SRT_CD": "035420"},
        "Other": [{"ISU_SRT_CD": "bad"}],
    }
    assert extract_rows(payload) == [
        {"ISU_SRT_CD": "005930"},
        {"ISU_SRT_CD": "000660"},
        {"ISU_SRT_CD": "035420"},
    ]
    assert extract_rows(None) == []
    assert extract_rows({}) == []


def test_match_row_and_resolve_ticker_from_rows() -> None:
    row = {"ISU_SRT_CD": "005930", "ISU_CD": "KR7005930003"}
    assert match_row(row, "005930")
    assert match_row(row, "5930003")  # suffix match on ISU_CD
    assert not match_row(row, "000660")
    assert not match_row({"ISU_NM": "삼성전자"}, "005930")

    rows = [{"ISU_SRT_CD": "091990"}]
    assert resolve_ticker_from_rows("091990", rows, suffix=".KQ") == "091990.KQ"
    assert resolve_ticker_from_rows(" 091990 ", rows, suffix=".KQ") == "091990.KQ"
    assert resolve_ticker_from_rows("005930", rows, suffix=".KS") is None
    assert resolve_ticker_from_rows("", rows, suffix=".KS") is None


def test_korean_market_helpers() -> None:
    assert is_korean_market_ticker("005930.KS")
    assert is_korean_market_ticker("005930.kq")
    assert is_korean_market_ticker("005930")
    assert not is_korean_market_ticker("AAPL")
    assert KR_SUFFIXES == (".KS", ".KQ")
    assert KR_NUMERIC_CODE_RE.fullmatch("005930")
    assert market_api_group("005930.ks") == {
        "listing_api": "stk_isu_base_info",
        "snapshot_api": "stk_bydd_trd",
        "market_name": "KOSPI",
    }
    assert market_api_group("005930.KQ") == {
        "listing_api": "ksq_isu_base_info",
        "snapshot_api": "ksq_bydd_trd",
        "market_name": "KOSDAQ",
    }
    assert market_api_group("AAPL") is None
    assert {suffix for suffix, _ in KOREAN_MARKET_CANDIDATES} == {".KS", ".KQ"}


def test_format_error_and_mapping_blocks() -> None:
    assert format_error_block("KRX Title", "missing") == (
        "## KRX Title\nStatus: unavailable\nDetails: missing\n"
    )
    assert format_mapping_block(
        "KRX Mapping",
        [("Ticker", "005930.KS"), ("Empty", None), ("Blank", ""), ("List", []), ("Dict", {})],
    ) == "## KRX Mapping\n- Ticker: 005930.KS\n"
    assert format_mapping_block("KRX Mapping", [("Empty", None)]) == (
        "## KRX Mapping\n- No official exchange fields were returned.\n"
    )


def test_listing_info_and_snapshot_fields_and_formatters() -> None:
    market_group = {"market_name": "KOSPI"}
    matched = {
        "ISU_CD": "KR7005930003",
        "ISU_SRT_CD": "005930",
        "ISU_ABBRV": "삼성전자",
        "ISU_ENG_NM": "Samsung Electronics",
        "MKT_NM": "KOSPI",
        "LIST_DD": "19750611",
        "PARVAL": "5000",
        "LIST_SHRS": "5969782550",
        "PROD_TP_NM": "보통주",
        "KIND_STKCERT_TP_NM": "보통주",
        "SECT_TP_NM": "제조업",
        "INDTP_NM": "전자부품",
    }
    assert dict(listing_info_fields("005930.KS", market_group, "005930", "20260523", matched)) == {
        "Ticker": "005930.KS",
        "Stock code": "005930",
        "Listing snapshot date": "20260523",
        "Issue code": "KR7005930003",
        "Short code": "005930",
        "Korean name": "삼성전자",
        "English name": "Samsung Electronics",
        "Market": "KOSPI",
        "Listing date": "19750611",
        "Par value": "5000",
        "Listed shares": "5969782550",
        "Product type": "보통주",
        "Security type": "보통주",
        "Section": "제조업",
        "Industry": "전자부품",
    }
    listing_block = format_listing_info_block(
        "005930.KS",
        market_group,
        "005930",
        "20260523",
        matched,
    )
    assert listing_block.startswith("## KRX Listing Info (KOSPI)\n- Ticker: 005930.KS\n")
    assert "- Short code: 005930\n" in listing_block

    snapshot_row = {
        "ISU_CD": "KR7005930003",
        "ISU_NM": "삼성전자",
        "BAS_DD": "20260522",
        "TDD_CLSPRC": "75000",
        "CMPPREVDD_PRC": "500",
        "FLUC_RT": "0.67",
        "ACC_TRDVOL": "1000",
    }
    fallback_fields = dict(
        listing_info_fallback_fields(
            "005930.KS",
            market_group,
            "005930",
            snapshot_row,
            "20260522",
        )
    )
    assert fallback_fields["Korean name"] == "삼성전자"
    assert fallback_fields["Snapshot trade date"] == "20260522"
    assert fallback_fields["Market"] == "KOSPI"
    fallback_block = format_listing_info_fallback_block(
        "005930.KS",
        market_group,
        "005930",
        snapshot_row,
        "20260522",
    )
    assert fallback_block.startswith(
        "## KRX Listing Info (KOSPI, fallback via daily trading snapshot)\n"
    )

    snapshot_fields = dict(market_snapshot_fields("005930.KS", "005930", snapshot_row, "20260522"))
    assert snapshot_fields["Trade date"] == "20260522"
    assert snapshot_fields["Close"] == "75000"
    assert snapshot_fields["Issue code"] == "KR7005930003"
    snapshot_block = format_market_snapshot_block(
        "005930.KS",
        market_group,
        "005930",
        snapshot_row,
        "20260522",
    )
    assert snapshot_block.startswith("## KRX Daily Trading Snapshot (KOSPI)\n")
    assert "- Ticker: 005930.KS\n" in snapshot_block


def test_custom_format_block_callback_is_used() -> None:
    calls = []

    def fake_format(title, fields):
        calls.append((title, list(fields)))
        return "custom"

    assert format_listing_info_block(
        "005930.KS",
        {"market_name": "KOSPI"},
        "005930",
        "20260523",
        {"ISU_CD": "KR7005930003"},
        format_block=fake_format,
    ) == "custom"
    assert calls[0][0] == "KRX Listing Info (KOSPI)"
    assert calls[0][1][0] == ("Ticker", "005930.KS")

    assert format_market_snapshot_block(
        "005930.KS",
        {"market_name": "KOSPI"},
        "005930",
        {"BAS_DD": "20260522"},
        "20260522",
        format_block=fake_format,
    ) == "custom"
    assert calls[1][0] == "KRX Daily Trading Snapshot (KOSPI)"


def test_format_service_result_block() -> None:
    service = {
        "api_id": "stk_bydd_trd",
        "service_name": "유가증권 일별매매정보",
        "group_label": "Stocks",
    }
    empty = format_service_result_block(service, {}, [])
    assert "## KRX Service Result - 유가증권 일별매매정보" in empty
    assert "- API ID: stk_bydd_trd" in empty
    assert "- Group: Stocks" in empty
    assert "- Request params: {}" in empty
    assert "- No rows were returned." in empty

    rows = [{"BAS_DD": "20260522"}, {"BAS_DD": "20260523"}, {"BAS_DD": "20260524"}]
    rendered = format_service_result_block(service, {"basDd": "20260522"}, rows, max_rows=2)
    assert (
        "- Request params: " + json.dumps({"basDd": "20260522"}, ensure_ascii=False, sort_keys=True)
        in rendered
    )
    assert "- Returned rows: 3" in rendered
    assert "### Row 1" in rendered and "### Row 2" in rendered
    assert "### Row 3" not in rendered
    assert "- Additional rows omitted: 1" in rendered


def test_format_service_catalog_group_filter_and_errors() -> None:
    catalog = format_service_catalog(
        SERVICE_GROUPS,
        min_interval_seconds=0.75,
        cache_ttl_seconds=900,
    )
    assert "## KRX Service Catalog" in catalog
    assert "calls are throttled to >= 0.75s apart and cached for 900s" in catalog
    assert "### Stocks (stocks)" in catalog
    assert "- 유가증권 일별매매정보: stk_bydd_trd" in catalog
    assert "### Derivatives (derivatives)" in catalog

    stocks_only = format_service_catalog(
        SERVICE_GROUPS,
        " STOCKS ",
        min_interval_seconds=0.75,
        cache_ttl_seconds=900,
    )
    assert "### Stocks (stocks)" in stocks_only
    assert "Derivatives" not in stocks_only

    missing = format_service_catalog(
        SERVICE_GROUPS,
        "missing",
        min_interval_seconds=0.75,
        cache_ttl_seconds=900,
    )
    assert missing == (
        "## KRX Service Catalog\nStatus: unavailable\nDetails: Unknown KRX service group: missing\n"
    )
