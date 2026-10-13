from __future__ import annotations

from pathlib import Path


def seed_web_app_report_artifacts(tmp_path: Path, markdown_body: str):
    markdown_path = tmp_path / "report.md"
    markdown_path.write_text(markdown_body, encoding="utf-8")
    docx_path = tmp_path / "report.docx"
    docx_path.write_bytes(b"fake-docx")
    return markdown_path, docx_path
