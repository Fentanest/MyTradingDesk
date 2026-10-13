from __future__ import annotations


def build_thinkpool_snapshot_headline(
    headline_date: str,
    headline_sn: int | None = None,
) -> dict:
    headline = {"title": "헤드라인", "wDate": headline_date}
    if headline_sn is not None:
        headline["sn"] = headline_sn
    return headline


def build_thinkpool_snapshot_analysis_summary(
    headline_date: str,
    headline_sn: int | None = None,
) -> dict:
    return {
        "boldSummary": {"text": "요약"},
        "thinSummaryList": [
            build_thinkpool_snapshot_headline(
                headline_date=headline_date,
                headline_sn=headline_sn,
            )
        ],
    }
