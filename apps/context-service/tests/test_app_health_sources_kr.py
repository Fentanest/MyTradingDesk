from __future__ import annotations

from app_health_sources_test_support import fetch_health_sources_payload


def test_health_sources_endpoint_surfaces_kr_catalog():
    payload = fetch_health_sources_payload()

    assert "reports" in payload["markets"]["kr"]
    assert payload["markets"]["kr"]["reports"][0]["id"]
    assert payload["markets"]["kr"]["reports"][0]["cache_ttl_seconds"] == payload["cache_ttl_seconds"]

    kr_company_overview_sources = {
        entry["source"] for entry in payload["markets"]["kr"]["company_overview"]
    }
    kr_community_sources = {
        entry["source"] for entry in payload["markets"]["kr"]["community"]
    }
    kr_market_sources = {
        entry["source"] for entry in payload["markets"]["kr"]["market"]
    }

    assert {"OpenDART 회사개요", "KRX 상장정보"} <= kr_company_overview_sources
    assert {"ThinkPool 토론", "Toss 커뮤니티"} <= kr_community_sources
    assert {
        "LS 현재가 스냅샷",
        "LS 실시간 10레벨 호가 store",
        "LS 선택종목 공매도·대차 추이",
        "LS 국내선물 현재가·호가·미결제",
        "KRX 파생 일별매매정보",
        "FRED 미국→한국 매크로 링키지",
        "Kalshi 연준 예측시장",
        "Polymarket 연준 예측시장",
        "CME Fed Funds 선물(ZQ) 기간구조",
    } <= kr_market_sources
