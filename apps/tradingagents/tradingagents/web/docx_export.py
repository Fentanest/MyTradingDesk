from __future__ import annotations

from dataclasses import dataclass
from datetime import datetime
import re
from pathlib import Path
from typing import Optional, Sequence

from bs4 import BeautifulSoup, NavigableString, Tag
from docx import Document
from docx.document import Document as DocumentObject
from docx.enum.section import WD_SECTION_START
from docx.enum.text import WD_ALIGN_PARAGRAPH
from docx.shared import Pt
from markdown import markdown

from tradingagents.report_artifacts import (
    build_indexed_report_artifact_filename,
    build_report_artifact_filename,
    report_timestamp_display,
)


@dataclass(frozen=True)
class DocxSectionSpec:
    key: str
    title: str
    markdown_text: str


def build_report_docx_bundle(
    output_dir: Path,
    ticker: str,
    analysis_date: str,
    sections: Sequence[DocxSectionSpec],
    generated_at: datetime | str | None = None,
) -> tuple[Optional[Path], dict[str, Path]]:
    if not sections:
        return None, {}

    output_dir.mkdir(parents=True, exist_ok=True)

    combined_path = output_dir / build_report_artifact_filename(
        ticker,
        generated_at,
        "complete_report",
        ".docx",
    )
    _build_combined_report_docx(combined_path, ticker, analysis_date, sections, generated_at=generated_at)

    section_dir = output_dir / "section_docx"
    section_dir.mkdir(parents=True, exist_ok=True)
    section_paths: dict[str, Path] = {}
    for index, section in enumerate(sections, start=1):
        file_name = build_indexed_report_artifact_filename(
            ticker,
            generated_at,
            index,
            _slugify(section.key),
            ".docx",
        )
        path = section_dir / file_name
        _build_single_section_docx(path, ticker, analysis_date, section, generated_at=generated_at)
        section_paths[section.key] = path

    return combined_path, section_paths


def _build_combined_report_docx(
    output_path: Path,
    ticker: str,
    analysis_date: str,
    sections: Sequence[DocxSectionSpec],
    generated_at: datetime | str | None = None,
) -> None:
    document = Document()
    _configure_document(document)
    doc_title = f"TradingAgents Report - {ticker} - {analysis_date}"

    title = document.add_paragraph()
    title.style = "Title"
    title.add_run(doc_title)

    meta = document.add_paragraph()
    meta.style = "Subtitle"
    meta.add_run(f"Generated: {report_timestamp_display(generated_at)}")

    for index, section in enumerate(sections):
        current_section = document.sections[0] if index == 0 else document.add_section(WD_SECTION_START.NEW_PAGE)
        _set_header_footer(current_section, doc_title, section.title)
        heading = document.add_paragraph()
        heading.style = "Heading 1"
        heading.add_run(section.title)
        _render_markdown_into_document(document, section.markdown_text)

    output_path.parent.mkdir(parents=True, exist_ok=True)
    document.save(output_path)


def _build_single_section_docx(
    output_path: Path,
    ticker: str,
    analysis_date: str,
    section: DocxSectionSpec,
    generated_at: datetime | str | None = None,
) -> None:
    document = Document()
    _configure_document(document)
    _set_header_footer(document.sections[0], f"TradingAgents Report - {ticker}", section.title)

    title = document.add_paragraph()
    title.style = "Title"
    title.add_run(section.title)

    meta = document.add_paragraph()
    meta.style = "Subtitle"
    meta.add_run(f"{ticker} · {analysis_date} · Generated {report_timestamp_display(generated_at)}")

    _render_markdown_into_document(document, section.markdown_text)

    output_path.parent.mkdir(parents=True, exist_ok=True)
    document.save(output_path)


def _configure_document(document: DocumentObject) -> None:
    normal_style = document.styles["Normal"]
    normal_style.font.name = "Malgun Gothic"
    normal_style.font.size = Pt(10.5)


def _set_header_footer(section, header_text: str, footer_text: str) -> None:
    section.header.is_linked_to_previous = False
    section.footer.is_linked_to_previous = False

    header = section.header.paragraphs[0]
    header.clear()
    header.alignment = WD_ALIGN_PARAGRAPH.CENTER
    header.add_run(header_text)

    footer = section.footer.paragraphs[0]
    footer.clear()
    footer.alignment = WD_ALIGN_PARAGRAPH.CENTER
    footer.add_run(footer_text)


def _render_markdown_into_document(document: DocumentObject, markdown_text: str) -> None:
    html = markdown(markdown_text or "", extensions=["tables", "fenced_code"])
    soup = BeautifulSoup(html, "html.parser")
    for node in soup.contents:
        if isinstance(node, NavigableString):
            text = str(node).strip()
            if text:
                document.add_paragraph(text)
            continue
        if isinstance(node, Tag):
            _render_block(document, node)


def _render_block(container, node: Tag) -> None:
    name = node.name or ""

    if name in {"h1", "h2", "h3", "h4", "h5", "h6"}:
        level = min(int(name[1]), 4)
        paragraph = container.add_paragraph()
        paragraph.style = f"Heading {level}"
        _append_inline(paragraph, node)
        return

    if name == "p":
        paragraph = container.add_paragraph()
        _append_inline(paragraph, node)
        return

    if name in {"ul", "ol"}:
        list_style = "List Number" if name == "ol" else "List Bullet"
        for item in node.find_all("li", recursive=False):
            paragraph = container.add_paragraph(style=list_style)
            for child in item.children:
                if isinstance(child, Tag) and child.name in {"ul", "ol"}:
                    _render_block(container, child)
                else:
                    _append_inline(paragraph, child)
        return

    if name == "pre":
        paragraph = container.add_paragraph()
        run = paragraph.add_run(node.get_text("\n", strip=False))
        run.font.name = "Consolas"
        return

    if name == "blockquote":
        paragraph = container.add_paragraph()
        paragraph.alignment = WD_ALIGN_PARAGRAPH.LEFT
        run = paragraph.add_run(node.get_text(" ", strip=True))
        run.italic = True
        return

    if name == "table":
        rows = node.find_all("tr")
        if not rows:
            return
        matrix = []
        header_row_index = None
        for idx, row in enumerate(rows):
            cells = row.find_all(["th", "td"])
            if not cells:
                continue
            if header_row_index is None and any(cell.name == "th" for cell in cells):
                header_row_index = idx
            matrix.append([cell.get_text(" ", strip=True) for cell in cells])
        if not matrix:
            return
        max_cols = max(len(row) for row in matrix)
        table = container.add_table(rows=len(matrix), cols=max_cols)
        table.style = "Table Grid"
        for row_index, row in enumerate(matrix):
            for col_index in range(max_cols):
                cell_text = row[col_index] if col_index < len(row) else ""
                cell_paragraph = table.cell(row_index, col_index).paragraphs[0]
                cell_paragraph.text = cell_text
                if header_row_index == row_index and cell_paragraph.runs:
                    cell_paragraph.runs[0].bold = True
        return

    if name == "hr":
        container.add_paragraph("─" * 24)
        return

    for child in node.children:
        if isinstance(child, Tag):
            _render_block(container, child)
        elif isinstance(child, NavigableString):
            text = str(child).strip()
            if text:
                container.add_paragraph(text)


def _append_inline(
    paragraph,
    node,
    *,
    bold: bool = False,
    italic: bool = False,
    code: bool = False,
    underline: bool = False,
) -> None:
    if isinstance(node, NavigableString):
        text = str(node)
        if not text:
            return
        run = paragraph.add_run(text)
        run.bold = bold
        run.italic = italic
        run.underline = underline
        if code:
            run.font.name = "Consolas"
        return

    if not isinstance(node, Tag):
        return

    if node.name == "br":
        paragraph.add_run().add_break()
        return

    next_bold = bold or node.name in {"strong", "b"}
    next_italic = italic or node.name in {"em", "i"}
    next_code = code or node.name == "code"
    next_underline = underline or node.name == "a"

    for child in node.children:
        _append_inline(
            paragraph,
            child,
            bold=next_bold,
            italic=next_italic,
            code=next_code,
            underline=next_underline,
        )


def _slugify(value: str) -> str:
    normalized = re.sub(r"[^A-Za-z0-9._-]+", "-", value.strip().lower())
    return normalized.strip("-") or "section"
