from __future__ import annotations

from fastapi.testclient import TestClient

import tradingagents.web.app as app_module
from tradingagents.web.report_html import (
    REPORT_HTML_CSP,
    render_report_html_document,
    sanitize_report_html,
)

from .web_app_reports_client_support import build_dummy_report_client
from .web_app_reports_manager_support import DummyManager


def test_report_html_sanitizer_blocks_xss_payloads() -> None:
    payload = (
        "# Heading\n\n"
        "<script>alert(1)</script>\n"
        "<img src=x onerror=alert(1)>\n"
        '<a href="JaVaScRiPt:alert(1)">click</a>\n'
        '<a href=" java\tscript:alert(1)">tab-click</a>\n'
        '<a href="\x01javascript:alert(1)">ctrl-click</a>\n'
        "<svg onload=alert(1)><script>evil()</script></svg>\n"
        '<embed src="https://evil.example/a.swf">after-embed\n'
        "<style>body{display:none}</style>after-style\n"
    )
    rendered = render_report_html_document(payload, "report.md")

    assert "<script" not in rendered
    assert "alert(1)" not in rendered
    assert "evil()" not in rendered
    assert "<img" not in rendered
    assert "onerror" not in rendered
    assert "<svg" not in rendered
    assert "onload" not in rendered
    assert "<embed" not in rendered
    assert "display:none" not in rendered
    assert "javascript:" not in rendered.lower()
    assert "<a>click</a>" in rendered
    assert "<a>tab-click</a>" in rendered
    assert "<a>ctrl-click</a>" in rendered
    assert "after-embed" in rendered
    assert "after-style" in rendered


def test_report_html_renders_safe_markdown_table_links_title_and_dark_mode() -> None:
    md = (
        "# Summary\n\n"
        "- item one\n"
        "- item two\n\n"
        "```python\n"
        "x = 1 < 2\n"
        "```\n\n"
        "| ColA | ColB |\n"
        "| --- | --- |\n"
        "| A1 | B1 |\n\n"
        "[Docs](https://example.com/report?a=1&b=2)\n"
    )
    rendered = render_report_html_document(md, 'report_<script>&"1".md')

    assert "<title>report_&lt;script&gt;&amp;&quot;1&quot;.md</title>" in rendered
    assert "<h1>Summary</h1>" in rendered
    assert "<ul>" in rendered and "<li>item one</li>" in rendered
    assert "<pre><code>x = 1 &lt; 2\n</code></pre>" in rendered
    assert '<div class="table-wrap"><table>' in rendered
    assert "</table></div>" in rendered
    assert ".table-wrap{overflow-x:auto;max-width:100%;}" in rendered
    assert (
        '<a href="https://example.com/report?a=1&amp;b=2" rel="noopener noreferrer">Docs</a>'
        in rendered
    )
    assert "@media (prefers-color-scheme: dark)" in rendered


def test_report_html_endpoint_sets_csp_and_sanitizes_body_and_title(
    tmp_path, monkeypatch
) -> None:
    client = build_dummy_report_client(
        tmp_path,
        monkeypatch,
        "# Safe\n\n<script>alert(1)</script>\n\n[ok](https://example.com)\n",
    )
    response = client.get("/api/runs/run-1/report/html")
    assert response.status_code == 200
    assert response.headers["content-security-policy"] == REPORT_HTML_CSP
    assert (
        response.headers["content-security-policy"]
        == "sandbox; default-src 'none'; style-src 'unsafe-inline'; "
        "img-src 'self' data:; base-uri 'none'; form-action 'none'"
    )
    assert "<h1>Safe</h1>" in response.text
    assert "<script" not in response.text
    assert "alert(1)" not in response.text
    assert '<a href="https://example.com" rel="noopener noreferrer">ok</a>' in response.text

    # Also verify filename escaping through the FastAPI route.
    evil_report = tmp_path / "run_<evil>&1.md"
    evil_report.write_text("# Title Test\n", encoding="utf-8")
    docx_file = tmp_path / "run.docx"
    docx_file.write_bytes(b"fake-docx")
    monkeypatch.setattr(app_module, "manager", DummyManager(evil_report, docx_file))
    escaped_response = TestClient(app_module.app).get("/api/runs/run-1/report/html")
    assert escaped_response.status_code == 200
    assert "<title>run_&lt;evil&gt;&amp;1.md</title>" in escaped_response.text


def test_sanitize_report_html_closes_unclosed_table_and_strips_disallowed_attrs() -> None:
    cleaned = sanitize_report_html(
        '<p onclick="evil()" style="color:red">hi</p><table><tr><td>v</td></tr>'
    )
    assert cleaned == '<p>hi</p><div class="table-wrap"><table><tr><td>v</td></tr></table></div>'
