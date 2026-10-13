from __future__ import annotations


def seed_runtime_saved_report(run_dir):
    saved_report_dir = run_dir / "saved_report"
    saved_report_dir.mkdir(parents=True, exist_ok=True)
    report_path = saved_report_dir / "20260526_120000_complete_report.md"
    report_docx_path = saved_report_dir / "20260526_120000_complete_report.docx"
    report_path.write_text("# report", encoding="utf-8")
    report_docx_path.write_bytes(b"docx")
    return report_path, report_docx_path
