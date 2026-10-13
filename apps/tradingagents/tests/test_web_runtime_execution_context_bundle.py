from __future__ import annotations

from tradingagents.web.runtime_execution import (
    apply_context_bundle_meta,
    build_context_bundle_messages,
    summarize_context_bundle,
)
from tradingagents.web.runtime_model import AnalysisRun
from tradingagents.web.runtime_serialization import serialize_run_payload


def test_context_bundle_execution_helpers_summarize_and_format_messages():
    bundle = {
        "status": "partial",
        "warnings": ["news stale", "community lagging"],
        "source_status": {
            "news": "stale",
            "community": "stale",
            "financials": "ok",
        },
        "source_recovery": {},
    }

    summary = summarize_context_bundle(bundle)
    messages = build_context_bundle_messages(bundle, summary)
    missing_messages = build_context_bundle_messages(None, summarize_context_bundle(None))

    assert summary == {
        "received": True,
        "status": "partial",
        "summary": "partial | ok 1 · stale 2 | 경고 2개",
        "warning": "news stale",
        "source_status": {
            "news": "stale",
            "community": "stale",
            "financials": "ok",
        },
        "source_recovery": {},
    }
    assert messages == [
        (
            "시스템",
            "context-service bundle 수신: partial | ok 1 · stale 2 | 경고 2개 (community=stale, financials=ok, news=stale)",
        ),
        ("경고", "news stale"),
    ]
    assert missing_messages == [
        ("시스템", "context-service bundle을 받지 못했습니다. 이번 실행은 빈 컨텍스트로 계속 진행합니다."),
    ]


def test_sec_recovery_positive_signal_survives_runtime_and_serialization():
    source_recovery = {
        "sec": {
            "status": "unavailable",
            "recovery_required": True,
            "ready_for_controlled_probe": True,
            "next_eligible_at": "2026-08-28T01:11:11Z",
            "last_result": "http_error",
            "last_status_code": 403,
            "stale": True,
        }
    }
    bundle = {
        "status": "partial",
        "warnings": [],
        "source_status": {"financials": "unavailable"},
        "source_recovery": source_recovery,
    }
    meta = summarize_context_bundle(bundle)
    run = AnalysisRun(run_id="recovery-positive", request={}, ticker="MSFT")

    apply_context_bundle_meta(run, meta)
    payload = serialize_run_payload(
        run,
        queue_snapshot=[],
        combined_paths={"markdown": None, "docx": None},
        include_logs=False,
        has_saved_report_dir=False,
    )

    assert meta["warning"] == (
        "SEC 공식 종목맵·재무가 unavailable 상태입니다. "
        "다음 통제 가능 시각: 2026-08-28T01:11:11Z"
    )
    assert run.context_bundle_recovery == source_recovery
    assert payload["context_bundle_recovery"] == source_recovery
