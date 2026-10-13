from __future__ import annotations


def build_report_lookup_artifacts(tmp_path):
    complete_report = tmp_path / "report.md"
    complete_report.write_text("# report", encoding="utf-8")
    complete_docx = tmp_path / "report.docx"
    complete_docx.write_bytes(b"docx")
    return complete_report, complete_docx
