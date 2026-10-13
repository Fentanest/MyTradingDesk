from __future__ import annotations

from tradingagents.report_manifest import load_report_manifest, write_report_manifest

from .report_manifest_io_test_support import build_sample_manifest


def test_report_manifest_roundtrips_through_disk(tmp_path):
    manifest = build_sample_manifest()

    report_dir = tmp_path / "report"
    report_dir.mkdir()

    written = write_report_manifest(report_dir, manifest)

    assert written.exists()
    assert load_report_manifest(report_dir) == manifest
