from __future__ import annotations

import re
from typing import Any


_HEADLINE_SOURCE_SUFFIX_RE = re.compile(r"\s+\(source:\s*([^)]+)\)\s*$", re.IGNORECASE)


def _headline_source_from_title(title: str) -> str:
    match = _HEADLINE_SOURCE_SUFFIX_RE.search(title or "")
    return match.group(1).strip() if match else ""


def _headline_display_title(title: str) -> str:
    return _HEADLINE_SOURCE_SUFFIX_RE.sub("", title or "").strip()


def _normalize_excerpt_preview(value: str, *, max_chars: int = 280) -> str:
    normalized = re.sub(r"\s+", " ", str(value or "").strip())
    if len(normalized) <= max_chars:
        return normalized
    clipped = normalized[:max_chars].rsplit(" ", 1)[0].rstrip(" ,.;:")
    return f"{clipped or normalized[:max_chars].rstrip()}..."


def extract_headline_entries(sections: list[dict[str, Any]]) -> list[dict[str, Any]]:
    entries: list[dict[str, Any]] = []

    for section in sections:
        title = str(section.get("title") or "").strip()
        if not title or title == "요약":
            continue

        source = ""
        published_at = ""
        link = ""
        excerpt = ""
        link_status = ""

        for item in section.get("items", []) or []:
            line = str(item or "").strip()
            if line.startswith("Source:"):
                source = line.removeprefix("Source:").strip()
                continue
            if line.startswith("Published:"):
                published_at = line.removeprefix("Published:").strip()
                continue
            if line.startswith("Link:"):
                link = line.removeprefix("Link:").strip()
                continue
            if line.startswith("Link status:"):
                link_status = line.removeprefix("Link status:").strip()
                continue
            if line.startswith("Body excerpt:"):
                excerpt = line.removeprefix("Body excerpt:").strip()

        if not excerpt:
            paragraph = next(
                (
                    str(value).strip()
                    for value in (section.get("paragraphs") or [])
                    if str(value or "").strip()
                ),
                "",
            )
            excerpt = paragraph
        source = source or _headline_source_from_title(title)
        display_title = _headline_display_title(title)
        full_excerpt = re.sub(r"\s+", " ", excerpt.strip())
        preview_excerpt = _normalize_excerpt_preview(full_excerpt)

        entries.append(
            {
                "title": display_title,
                "source": source,
                "published_at": published_at,
                "link": link,
                "excerpt": preview_excerpt,
                "full_excerpt": full_excerpt,
                "link_status": "available" if link else (link_status or "missing"),
            }
        )

    return entries


def extract_community_entries(markdown: str, sections: list[dict[str, Any]]) -> list[dict[str, str]]:
    entries: list[dict[str, str]] = []

    for section in sections:
        title = str(section.get("title") or "").strip()
        if not title or title == "요약":
            continue

        writer = ""
        published_at = ""
        link = ""
        excerpt = ""

        for item in section.get("items", []) or []:
            line = str(item or "").strip()
            if line.startswith("Writer:"):
                writer = line.removeprefix("Writer:").strip()
                continue
            if line.startswith("Written at:"):
                published_at = line.removeprefix("Written at:").strip()
                continue
            if line.startswith("Link:"):
                link = line.removeprefix("Link:").strip()
                continue
            if line.startswith("Content excerpt:"):
                excerpt = line.removeprefix("Content excerpt:").strip()

        if not excerpt:
            excerpt = next(
                (
                    str(value).strip()
                    for value in (section.get("paragraphs") or [])
                    if str(value or "").strip()
                ),
                "",
            )

        entries.append(
            {
                "title": title,
                "author": writer,
                "published_at": published_at,
                "link": link,
                "excerpt": excerpt,
            }
        )

    if entries:
        return entries

    for raw_line in (markdown or "").splitlines():
        line = raw_line.strip()
        if not line or not line.startswith("["):
            continue
        match = re.match(
            r"^\[(?P<published_at>[^\]]+?)\s*·\s*@?(?P<author>[^·\]]+?)\s*·\s*(?P<sentiment>[^\]]+)\]\s*(?P<excerpt>.+)$",
            line,
        )
        if not match:
            continue
        entries.append(
            {
                "title": "",
                "author": match.group("author").strip(),
                "published_at": match.group("published_at").strip(),
                "link": "",
                "excerpt": match.group("excerpt").strip(),
                "sentiment": match.group("sentiment").strip(),
            }
        )

    return entries
