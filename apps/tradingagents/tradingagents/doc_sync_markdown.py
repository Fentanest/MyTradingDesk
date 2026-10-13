from __future__ import annotations

import argparse
from pathlib import Path

from .doc_sync_registry import (
    DATA_SOURCE_DOC_SYNC_REGISTRY,
    PROMPT_DOC_SYNC_REGISTRY,
    DocSyncEntry,
)


REPO_ROOT = Path(__file__).resolve().parents[3]
DOC_SYNC_MATRIX_PATH = REPO_ROOT / "docs" / "tradingagents" / "doc-sync-matrix.md"
DOC_SYNC_BY_DOCUMENT_PATH = REPO_ROOT / "docs" / "tradingagents" / "doc-sync-by-document.md"


def _format_repo_relative_path(path: str) -> str:
    return f"`{path}`"


def _format_doc_paths(doc_paths: tuple[str, ...]) -> str:
    return "<br>".join(_format_repo_relative_path(path) for path in doc_paths)


def _render_registry_table(entries: tuple[DocSyncEntry, ...]) -> str:
    lines = [
        "| Key | Owner | Source | Sync Docs | Notes |",
        "| --- | --- | --- | --- | --- |",
    ]
    for entry in entries:
        lines.append(
            "| "
            f"`{entry.key}` | "
            f"{entry.owner} | "
            f"{_format_repo_relative_path(entry.source_path)} | "
            f"{_format_doc_paths(entry.doc_paths)} | "
            f"{entry.notes} |"
        )
    return "\n".join(lines)


def _group_entries_by_doc_path(entries: tuple[DocSyncEntry, ...]) -> dict[str, tuple[DocSyncEntry, ...]]:
    grouped: dict[str, list[DocSyncEntry]] = {}
    for entry in entries:
        for doc_path in entry.doc_paths:
            grouped.setdefault(doc_path, []).append(entry)
    return {
        doc_path: tuple(grouped[doc_path])
        for doc_path in sorted(grouped)
    }


def _render_doc_index_table(entries: tuple[DocSyncEntry, ...]) -> str:
    lines = [
        "| Doc | Categories | Entry Keys | Sources |",
        "| --- | --- | --- | --- |",
    ]
    for doc_path, grouped_entries in _group_entries_by_doc_path(entries).items():
        categories = "<br>".join(
            sorted({entry.category for entry in grouped_entries})
        )
        entry_keys = "<br>".join(f"`{entry.key}`" for entry in grouped_entries)
        source_paths = "<br>".join(
            _format_repo_relative_path(entry.source_path) for entry in grouped_entries
        )
        lines.append(
            "| "
            f"{_format_repo_relative_path(doc_path)} | "
            f"{categories} | "
            f"{entry_keys} | "
            f"{source_paths} |"
        )
    return "\n".join(lines)


def _render_doc_scoped_sections(entries: tuple[DocSyncEntry, ...]) -> str:
    sections: list[str] = []
    for doc_path, grouped_entries in _group_entries_by_doc_path(entries).items():
        categories = ", ".join(sorted({entry.category for entry in grouped_entries}))
        sections.extend(
            (
                f"## `{doc_path}`",
                "",
                f"- linked entries: `{len(grouped_entries)}`",
                f"- categories: `{categories}`",
                "",
                _render_registry_table(grouped_entries),
                "",
            )
        )
    return "\n".join(sections)


def render_doc_sync_matrix() -> str:
    all_entries = PROMPT_DOC_SYNC_REGISTRY + DATA_SOURCE_DOC_SYNC_REGISTRY
    prompt_table = _render_registry_table(PROMPT_DOC_SYNC_REGISTRY)
    source_table = _render_registry_table(DATA_SOURCE_DOC_SYNC_REGISTRY)
    doc_index_table = _render_doc_index_table(all_entries)

    return "\n".join(
        (
            "# TradingAgents Doc Sync Matrix",
            "",
            "이 문서는 `apps/tradingagents/tradingagents/doc_sync_registry.py`를 사람이 빠르게 훑어볼 수 있는 markdown 표로 펼친 것이다.",
            "수정 기준은 항상 `tradingagents/doc_sync_registry.py`이고, 이 파일은 그 registry에서 다시 생성한다.",
            "",
            "재생성 명령:",
            "",
            "```bash",
            "PYTHONPATH=apps/tradingagents python -m tradingagents.doc_sync_markdown",
            "```",
            "",
            "## Prompt Modules",
            "",
            f"총 `{len(PROMPT_DOC_SYNC_REGISTRY)}`개 prompt-bearing 모듈을 추적한다.",
            "",
            prompt_table,
            "",
            "## Source And Context Modules",
            "",
            f"총 `{len(DATA_SOURCE_DOC_SYNC_REGISTRY)}`개 source/context 모듈을 추적한다.",
            "",
            source_table,
            "",
            "## Documents By Sync Scope",
            "",
            f"총 `{len(_group_entries_by_doc_path(all_entries))}`개 운영 문서를 역인덱스로 추적한다.",
            "",
            doc_index_table,
            "",
        )
    )


def render_doc_sync_by_document() -> str:
    all_entries = PROMPT_DOC_SYNC_REGISTRY + DATA_SOURCE_DOC_SYNC_REGISTRY
    return "\n".join(
        (
            "# TradingAgents Doc Sync By Document",
            "",
            "이 문서는 `apps/tradingagents/tradingagents/doc_sync_registry.py`를 문서별 filtered export로 펼친 것이다.",
            "특정 운영 문서를 수정할 때 어떤 코드 엔트리를 같이 열어야 하는지 빠르게 좁혀 볼 때 쓴다.",
            "",
            "재생성 명령:",
            "",
            "```bash",
            "PYTHONPATH=apps/tradingagents python -m tradingagents.doc_sync_markdown --view by-document",
            "```",
            "",
            f"총 `{len(_group_entries_by_doc_path(all_entries))}`개 운영 문서를 기준으로 filtered export를 유지한다.",
            "",
            _render_doc_scoped_sections(all_entries),
        )
    )


def write_doc_sync_matrix(path: Path = DOC_SYNC_MATRIX_PATH) -> Path:
    path.write_text(render_doc_sync_matrix(), encoding="utf-8")
    return path


def write_doc_sync_by_document(path: Path = DOC_SYNC_BY_DOCUMENT_PATH) -> Path:
    path.write_text(render_doc_sync_by_document(), encoding="utf-8")
    return path


def main() -> None:
    parser = argparse.ArgumentParser(description="Render TradingAgents doc-sync markdown exports.")
    parser.add_argument(
        "--view",
        choices=("matrix", "by-document"),
        default="matrix",
        help="Which generated doc-sync view to print.",
    )
    args = parser.parse_args()

    if args.view == "by-document":
        print(render_doc_sync_by_document(), end="")
        return

    print(render_doc_sync_matrix(), end="")


if __name__ == "__main__":
    main()
