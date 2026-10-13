from __future__ import annotations


def build_fake_history_panels() -> dict:
    return {
        "headlines": {"kind": "headlines", "title": "헤드라인", "markdown": "", "status": "empty"},
        "community": {"kind": "community", "title": "커뮤니티", "markdown": "", "status": "empty"},
        "financials": {"kind": "financials", "title": "재무제표", "markdown": "", "status": "ok"},
        "broker_reports": {"kind": "broker_reports", "title": "리포트", "markdown": "", "status": "empty"},
        "official_filings": {"kind": "official_filings", "title": "공시", "markdown": "", "status": "empty"},
        "company_overview": {"kind": "company_overview", "title": "개요", "markdown": "", "status": "ok"},
    }
