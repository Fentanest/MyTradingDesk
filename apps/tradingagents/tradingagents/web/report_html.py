"""Strict stdlib HTML sanitizer and document renderer for run reports."""

from __future__ import annotations

import html
import re
from html.parser import HTMLParser

from markdown import markdown

REPORT_HTML_CSP = (
    "sandbox; default-src 'none'; style-src 'unsafe-inline'; "
    "img-src 'self' data:; base-uri 'none'; form-action 'none'"
)

DROP_CONTENT_TAGS = frozenset(
    {"script", "style", "iframe", "object", "embed", "svg", "math", "template"}
)
_VOID_DROP_TAGS = frozenset({"embed"})

ALLOWED_TAGS = frozenset(
    {
        "h1",
        "h2",
        "h3",
        "h4",
        "h5",
        "h6",
        "p",
        "br",
        "hr",
        "ul",
        "ol",
        "li",
        "blockquote",
        "pre",
        "code",
        "strong",
        "em",
        "b",
        "i",
        "del",
        "table",
        "thead",
        "tbody",
        "tr",
        "th",
        "td",
        "a",
        "div",
        "span",
    }
)
VOID_TAGS = frozenset({"br", "hr"})

_ALLOWED_HREF_PREFIXES = ("http://", "https://", "mailto:", "#")
_CONTROL_CHAR_RE = re.compile(r"[\x00-\x1f\x7f]+")
_WHITESPACE_RE = re.compile(r"\s+")

_REPORT_STYLE = (
    "body{margin:0;background:#f8fafc;color:#0f172a;font-family:system-ui,sans-serif;}"
    "main{max-width:960px;margin:0 auto;padding:40px 24px 80px;line-height:1.7;}"
    "article{background:#fff;border:1px solid #e2e8f0;border-radius:24px;padding:32px;"
    "box-shadow:0 10px 30px rgba(15,23,42,.06);}"
    "h1,h2,h3{line-height:1.25;}code,pre{background:#f1f5f9;border-radius:12px;}"
    "pre{padding:16px;overflow:auto;}"
    ".table-wrap{overflow-x:auto;max-width:100%;}"
    "table{border-collapse:collapse;width:100%;margin:24px 0;}"
    "th,td{border:1px solid #cbd5e1;padding:10px;text-align:left;}"
    "a{color:#0f766e;}"
    "blockquote{margin:0;padding:0 16px;border-left:4px solid #94a3b8;color:#334155;}"
    "@media (prefers-color-scheme: dark){"
    "body{background:#0f172a;color:#e2e8f0;}"
    "article{background:#1e293b;border-color:#334155;box-shadow:0 10px 30px rgba(0,0,0,.35);}"
    "code,pre{background:#0f172a;color:#e2e8f0;}"
    "th,td{border-color:#475569;}"
    "a{color:#5eead4;}"
    "blockquote{border-left-color:#64748b;color:#cbd5e1;}"
    "}"
)


def _sanitize_href(raw_href: str) -> str | None:
    cleaned = _CONTROL_CHAR_RE.sub("", raw_href).strip()
    if not cleaned:
        return None
    normalized = _WHITESPACE_RE.sub("", cleaned).lower()
    if normalized.startswith(_ALLOWED_HREF_PREFIXES):
        return cleaned
    return None


class _ReportHTMLSanitizer(HTMLParser):
    def __init__(self) -> None:
        super().__init__(convert_charrefs=True)
        self._parts: list[str] = []
        self._drop_depth = 0
        self._table_depth = 0

    def _emit_open_tag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        if tag == "table":
            self._table_depth += 1
            self._parts.append('<div class="table-wrap"><table>')
            return
        if tag == "a":
            href: str | None = None
            for attr_name, attr_val in attrs:
                if attr_name.lower() == "href" and attr_val is not None:
                    href = _sanitize_href(attr_val)
                    break
            if href is not None:
                escaped_href = html.escape(href, quote=True)
                self._parts.append(
                    f'<a href="{escaped_href}" rel="noopener noreferrer">'
                )
            else:
                self._parts.append("<a>")
            return
        self._parts.append(f"<{tag}>")

    def handle_starttag(
        self, tag: str, attrs: list[tuple[str, str | None]]
    ) -> None:
        tag_lower = tag.lower()
        if tag_lower in DROP_CONTENT_TAGS:
            if tag_lower not in _VOID_DROP_TAGS:
                self._drop_depth += 1
            return
        if self._drop_depth > 0 or tag_lower not in ALLOWED_TAGS:
            return
        self._emit_open_tag(tag_lower, attrs)

    def handle_startendtag(
        self, tag: str, attrs: list[tuple[str, str | None]]
    ) -> None:
        tag_lower = tag.lower()
        if tag_lower in DROP_CONTENT_TAGS or self._drop_depth > 0:
            return
        if tag_lower not in ALLOWED_TAGS:
            return
        if tag_lower in VOID_TAGS:
            self._parts.append(f"<{tag_lower}>")
            return
        self._emit_open_tag(tag_lower, attrs)
        if tag_lower == "table":
            self._table_depth = max(0, self._table_depth - 1)
            self._parts.append("</table></div>")
        else:
            self._parts.append(f"</{tag_lower}>")

    def handle_endtag(self, tag: str) -> None:
        tag_lower = tag.lower()
        if tag_lower in DROP_CONTENT_TAGS:
            if tag_lower not in _VOID_DROP_TAGS:
                self._drop_depth = max(0, self._drop_depth - 1)
            return
        if self._drop_depth > 0 or tag_lower not in ALLOWED_TAGS or tag_lower in VOID_TAGS:
            return
        if tag_lower == "table":
            if self._table_depth > 0:
                self._table_depth -= 1
                self._parts.append("</table></div>")
            return
        self._parts.append(f"</{tag_lower}>")

    def handle_data(self, data: str) -> None:
        if self._drop_depth > 0:
            return
        self._parts.append(html.escape(data, quote=True))

    def get_html(self) -> str:
        while self._table_depth > 0:
            self._table_depth -= 1
            self._parts.append("</table></div>")
        return "".join(self._parts)


def sanitize_report_html(raw_html: str) -> str:
    """Sanitize rendered report HTML using a strict stdlib allowlist."""
    parser = _ReportHTMLSanitizer()
    parser.feed(raw_html)
    parser.close()
    return parser.get_html()


def render_report_html_document(markdown_text: str, title: str) -> str:
    """Render Markdown to a sanitized standalone HTML report document."""
    raw_body_html = markdown(markdown_text, extensions=["tables", "fenced_code"])
    body_html = sanitize_report_html(raw_body_html)
    safe_title = html.escape(title, quote=True)
    return (
        "<!doctype html><html lang='ko'><head><meta charset='utf-8'>"
        f"<title>{safe_title}</title>"
        "<meta name='viewport' content='width=device-width, initial-scale=1'>"
        f"<style>{_REPORT_STYLE}</style></head><body><main><article>"
        f"{body_html}</article></main></body></html>"
    )
