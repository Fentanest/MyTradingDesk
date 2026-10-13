from __future__ import annotations


def sample_bundle(analysis_date: str, scope: str = "bundle") -> dict:
    return {
        "status": "ok",
        "scope": scope,
        "market": "kr",
        "ticker": "005930",
        "analysis_date": analysis_date,
        "generated_at": f"{analysis_date}T09:00:00Z",
        "overview": {"company_query": "삼성전자"},
        "source_status": {},
        "warnings": [],
        "analyst_blocks": {},
        "panels": {
            "headlines": {"kind": "headlines", "title": "헤드라인", "markdown": analysis_date, "status": "ok"},
            "community": {"kind": "community", "title": "커뮤니티", "markdown": analysis_date, "status": "ok"},
            "financials": {"kind": "financials", "title": "재무제표", "markdown": analysis_date, "status": "ok"},
            "broker_reports": {"kind": "broker_reports", "title": "리포트", "markdown": analysis_date, "status": "ok"},
            "official_filings": {"kind": "official_filings", "title": "공시", "markdown": analysis_date, "status": "ok"},
            "company_overview": {"kind": "company_overview", "title": "개요", "markdown": analysis_date, "status": "ok"},
        },
    }
