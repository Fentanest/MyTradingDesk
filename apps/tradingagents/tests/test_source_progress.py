from __future__ import annotations

from tradingagents.source_progress import (
    SOURCE_PROGRESS_CATALOG,
    analysis_started_message,
    collection_result_messages,
    collection_started_message,
    source_catalog_payload,
)


def test_source_catalog_is_stable_and_copy_safe():
    payload = source_catalog_payload()
    assert [item["key"] for item in payload] == [
        "overview", "market", "financials", "reports", "official", "news", "community"
    ]
    payload[0]["label"] = "mutated"
    assert SOURCE_PROGRESS_CATALOG[0]["label"] == "종목 개요"


def test_forced_source_failure_is_visible_before_analysis_message():
    started = collection_started_message()
    results = collection_result_messages(
        {"source_status": {"market": "ok", "financials": "forced_failure"}}
    )
    timeline = [started, *results, analysis_started_message()]

    failure_index = next(i for i, item in enumerate(timeline) if "수집 실패" in item[1])
    analysis_index = next(i for i, item in enumerate(timeline) if item[1] == "수집한 정보를 분석 중입니다.")
    assert timeline[failure_index][0] == "오류"
    assert "보고서 누락 영역: 펀더멘털 분석" in timeline[failure_index][1]
    assert failure_index < analysis_index
