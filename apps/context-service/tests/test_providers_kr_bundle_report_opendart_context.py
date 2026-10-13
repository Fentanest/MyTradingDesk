from __future__ import annotations

from service.providers import kr as kr_provider

from kr_bundle_reports_test_support import stub_kr_reports_scope


def test_build_kr_bundle_propagates_opendart_report_context_to_subsections(monkeypatch):
    stub_kr_reports_scope(
        monkeypatch,
        earnings_call_transcript=(
            "## OpenDART periodic-report body snapshot for 005930.KS\n"
            "- Report: 분기보고서 (2026.03)\n"
            "- Receipt date: 20260515\n"
            "### Headings discovered\n"
            "- 사업 개요\n"
            "### Body excerpts\n"
            "- 반도체 업황 설명\n"
        ),
    )

    bundle = kr_provider.build_kr_bundle("005930", "2026-05-23", scope="reports")

    entries = bundle["panels"]["broker_reports"]["meta"]["report_entries"]
    assert len(entries) == 1
    assert entries[0]["source"] == "OpenDART 본문"
    assert entries[0]["published_at"] == "2026-05-15"
    assert entries[0]["title"] == "OpenDART periodic-report body snapshot for 005930.KS"
    assert {entry["title"] for entry in entries}.isdisjoint(
        {"Headings discovered", "Body excerpts"}
    )
