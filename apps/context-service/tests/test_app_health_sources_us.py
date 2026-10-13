from __future__ import annotations

from app_health_sources_test_support import fetch_health_sources_payload


def test_health_sources_endpoint_surfaces_us_catalog():
    payload = fetch_health_sources_payload()

    us_community_sources = {
        entry["source"] for entry in payload["markets"]["us"]["community"]
    }
    us_official_sources = {
        entry["source"] for entry in payload["markets"]["us"]["official"]
    }
    us_headline_sources = {
        entry["source"] for entry in payload["markets"]["us"]["headlines"]
    }
    us_market_sources = {
        entry["source"] for entry in payload["markets"]["us"]["market"]
    }
    us_overview_sources = {
        entry["source"] for entry in payload["markets"]["us"]["company_overview"]
    }

    assert {"StockTwits", "Reddit"} <= us_community_sources
    assert {"SEC 공시 본문", "SEC 주석"} <= us_official_sources
    assert {"Finnhub 종목 뉴스", "Finnhub 글로벌 뉴스"} <= us_headline_sources
    assert {
        "LS NQ/ES 시세 + CFTC 주간 포지션",
        "FRED 미국 매크로 국면",
        "Kalshi 연준 예측시장",
        "Polymarket 연준 예측시장",
        "CME Fed Funds 선물(ZQ) 기간구조",
    } <= us_market_sources
    assert {"Finnhub company profile2 + metric"} <= us_overview_sources
