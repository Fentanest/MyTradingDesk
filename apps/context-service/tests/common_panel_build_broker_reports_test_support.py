from __future__ import annotations

from service.providers.common import build_panel


def build_broker_reports_panel():
    return build_panel(
        "증권사 리포트",
        (
            "### AI 메모리 업사이클 재개\n"
            "- Company: 삼성전자\n"
            "- Broker: 미래에셋증권\n"
            "- Date: 2026-05-23\n"
            "- Views: 180\n"
            "- PDF: https://example.com/report.pdf\n"
            "- Original-text excerpt: HBM 수요와 서버 믹스 개선이 핵심입니다.\n"
            "- Target price raised to KRW 120,000.\n"
        ),
        kind="broker_reports",
        status="ok",
    )
