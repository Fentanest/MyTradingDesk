from __future__ import annotations


def build_fake_bundle_panels() -> dict[str, dict]:
    return {
        "headlines": {"kind": "headlines", "title": "헤드라인", "markdown": "headline", "status": "ok"},
        "community": {"kind": "community", "title": "커뮤니티", "markdown": "community", "status": "ok"},
        "financials": {"kind": "financials", "title": "재무제표", "markdown": "financials", "status": "ok"},
        "broker_reports": {"kind": "broker_reports", "title": "리포트", "markdown": "reports", "status": "ok"},
        "official_filings": {"kind": "official_filings", "title": "공시", "markdown": "official", "status": "ok"},
        "company_overview": {"kind": "company_overview", "title": "개요", "markdown": "overview", "status": "ok"},
    }
