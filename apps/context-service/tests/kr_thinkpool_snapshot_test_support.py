from __future__ import annotations

from kr_thinkpool_snapshot_payload_support import (
    build_thinkpool_snapshot_analysis_summary,
    build_thinkpool_snapshot_issue_keywords,
)
from service.providers.adapters import kr_thinkpool


def install_thinkpool_snapshot_common_fakes(
    monkeypatch,
    *,
    headline_date: str,
    headline_sn: int | None = None,
) -> None:
    monkeypatch.setattr(
        kr_thinkpool,
        "_fetch_thinkpool_upjong",
        lambda stock_code: {"type": "KOSPI", "ctName": "반도체"},
    )

    monkeypatch.setattr(
        kr_thinkpool,
        "_fetch_thinkpool_analysis_summary",
        lambda stock_code: build_thinkpool_snapshot_analysis_summary(
            headline_date=headline_date,
            headline_sn=headline_sn,
        ),
    )
    monkeypatch.setattr(
        kr_thinkpool,
        "_fetch_thinkpool_issue_keywords",
        lambda stock_code: build_thinkpool_snapshot_issue_keywords(),
    )
