from __future__ import annotations


def build_fake_bundle_cache_alias_payload(market: str, ticker: str, analysis_date: str, scope: str):
    return {
        "status": "ok",
        "scope": scope,
        "market": market,
        "ticker": ticker,
        "requested_ticker": ticker,
        "analysis_date": analysis_date,
        "generated_at": "2026-05-23T12:00:00Z",
        "overview": {
            "requested_ticker": ticker,
            "normalized_ticker": "005930.KS",
            "company_query": "005930.KS",
        },
        "source_status": {},
        "warnings": [],
        "analyst_blocks": {},
        "panels": {
            "headlines": {"kind": "headlines", "title": "헤드라인", "markdown": "", "status": "empty"},
            "community": {"kind": "community", "title": "커뮤니티", "markdown": "", "status": "empty"},
            "financials": {"kind": "financials", "title": "재무제표", "markdown": "", "status": "empty"},
            "broker_reports": {"kind": "broker_reports", "title": "리포트", "markdown": "", "status": "empty"},
            "official_filings": {"kind": "official_filings", "title": "공시", "markdown": "", "status": "empty"},
            "company_overview": {"kind": "company_overview", "title": "개요", "markdown": "", "status": "ok"},
        },
    }
