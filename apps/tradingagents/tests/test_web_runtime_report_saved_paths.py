from __future__ import annotations

from .runtime_report_saved_report_fixture_support import build_runtime_report_manager


def test_report_accessors_infer_saved_report_paths(tmp_path, monkeypatch):
    manager, run, _run_dir, report_path, report_docx_path = build_runtime_report_manager(
        tmp_path,
        monkeypatch,
    )

    assert manager.get_report_file("run-1") == report_path
    assert manager.get_report_docx_file("run-1") == report_docx_path
    assert run.report_file == str(report_path)
    assert run.report_docx_file == str(report_docx_path)
