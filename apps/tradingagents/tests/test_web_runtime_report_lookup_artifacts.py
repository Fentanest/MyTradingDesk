from __future__ import annotations

from .runtime_report_lookup_build_support import build_report_lookup_results_fixture
from .runtime_report_lookup_run_fixture_support import build_report_lookup_runs


def test_build_report_lookup_results_filters_completed_runs_and_keeps_artifact_flags(
    tmp_path,
):
    lookup = build_report_lookup_results_fixture(*build_report_lookup_runs(tmp_path))

    assert lookup["count"] == 1
    assert lookup["items"][0]["run_id"] == "run-1"
    assert lookup["items"][0]["report_available"] is True
    assert lookup["items"][0]["report_docx_available"] is True
    assert lookup["items"][0]["structured_report_available"] is True
